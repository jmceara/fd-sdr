package kiwisdr

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/internal/backoff"
	"github.com/jmceara/fd-sdr/internal/wsclient"
)

// Start asks the server to stream and launches the reader and the keep-alive. A connection that the server
// dropped since Open is made again.
func (d *Device) Start(ctx context.Context, sink driver.Sink) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("kiwisdr: device closed")
	}
	if d.started {
		return driver.ErrBusy
	}
	if err := d.beginLocked(d.conn); err != nil {
		if d.opts.NoReconnect {
			return err
		}
		_ = d.conn.Close() // the reader finds it closed and reconnects
	}
	d.started = true
	ctx, d.cancel = context.WithCancel(ctx)
	d.done = make(chan struct{})
	go d.run(ctx, sink, d.conn, d.done)
	return nil
}

// Err reports why the stream ended on its own (matches driver.ErrLost), or nil.
func (d *Device) Err() error {
	if p := d.err.Load(); p != nil {
		return *p
	}
	return nil
}

// Done is closed when the stream has ended (nil before Start).
func (d *Device) Done() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.done
}

// Close stops the stream, waits for the reader and closes the connection, which frees the server's channel.
func (d *Device) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	cancel, done, conn := d.cancel, d.done, d.conn
	d.conn = nil
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if conn != nil {
		_ = conn.Close()
	}
	if done != nil {
		<-done
	}
	return nil
}

func (d *Device) fail(err error) { d.err.CompareAndSwap(nil, &err) }

// stream is the state of the reader.
type stream struct {
	seq   uint64 // of the next block
	last  uint32 // sequence number of the last frame
	have  bool   // last is of this connection
	fresh bool   // the next block is the first of this connection
}

func (d *Device) run(ctx context.Context, sink driver.Sink, conn *wsclient.Conn, done chan struct{}) {
	defer close(done)
	defer func() {
		if r := recover(); r != nil {
			d.fail(fmt.Errorf("%w: kiwisdr %s: reader panic: %v", driver.ErrLost, d.addr, r))
		}
	}()
	// The end of ctx must not leave the reader waiting for the server.
	stop := context.AfterFunc(ctx, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.conn != nil {
			_ = d.conn.Close()
		}
	})
	defer stop()
	kctx, endKeep := context.WithCancel(ctx)
	kept := make(chan struct{})
	go d.keepAlive(kctx, kept)
	defer func() { endKeep(); <-kept }()

	bo := backoff.New(backoff.Policy{Initial: d.opts.BackoffMin, Max: d.opts.BackoffMax}, d.opts.seed)
	since := d.opts.clock.Now()
	st := stream{fresh: true}
	for ctx.Err() == nil {
		err := d.readOne(conn, sink, &st)
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if d.opts.NoReconnect {
			d.fail(fmt.Errorf("%w: kiwisdr %s: %w", driver.ErrLost, d.addr, err))
			return
		}
		if d.opts.clock.Now().Sub(since) >= steadyAfter {
			bo.Reset() // else the waits go on growing: the server accepts and then drops
		}
		if conn, err = d.reconnect(ctx, conn, bo); err != nil {
			return // closed or cancelled
		}
		since = d.opts.clock.Now()
		st = stream{seq: st.seq + 1, fresh: true} // one Seq left out: consumers see the gap
	}
}

// keepAlive tells the server that the client is still there; without it the server ends the connection.
func (d *Device) keepAlive(ctx context.Context, done chan struct{}) {
	defer close(done)
	t := time.NewTicker(d.opts.keepAlive)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.mu.Lock()
			conn := d.conn
			d.mu.Unlock()
			if conn != nil && conn.WriteText(cmdKeepAlive) != nil {
				_ = conn.Close()
			}
		}
	}
}

// readOne reads and handles one message; an error means the connection is unusable.
func (d *Device) readOne(conn *wsclient.Conn, sink driver.Sink, st *stream) error {
	_ = conn.SetReadDeadline(time.Now().Add(d.opts.ReadTimeout))
	_, msg, err := conn.Read()
	if err != nil {
		return err
	}
	if len(msg) < tagBytes {
		return fmt.Errorf("%w: message of %d bytes", ErrProtocol, len(msg))
	}
	switch body := msg[tagBytes:]; string(msg[:tagBytes]) {
	case tagMsg:
		rate, _, err := d.onMsg(body)
		if err != nil {
			return err
		}
		if rate > 0 && rate != d.Rate() {
			return fmt.Errorf("%w: the sample rate changed to %d", ErrProtocol, rate)
		}
	case tagSound:
		s, err := parseSound(body)
		if err != nil {
			return err
		}
		d.deliver(s, sink, st)
	}
	return nil
}

// deliver cuts one frame into pooled cs16 blocks. Frames from before the server switched to plain I/Q are left out.
func (d *Device) deliver(s sound, sink driver.Sink, st *stream) {
	d.smeter.Store(uint32(s.smeter))
	if st.have {
		if gap := s.sequence - st.last - 1; gap != 0 && gap < 1<<31 {
			d.lost.Add(uint64(gap))
			st.seq++ // consumers see the gap
		}
	}
	st.last, st.have = s.sequence, true
	now := time.Now().UnixNano()
	for iq := s.iq; len(iq) > 0; {
		b := d.pool.Get()
		n := min(len(iq), len(b.Samples))
		b.Samples = b.Samples[:n]
		s.toCS16(b.Samples, iq[:n])
		iq = iq[n:]
		b.Format, b.Seq, b.CaptureNs, b.Rate = driver.FormatCS16, st.seq, now, d.Rate()
		d.mu.Lock()
		b.Center = d.center
		b.Retuned = d.retune.Swap(false) || st.fresh
		d.mu.Unlock()
		st.fresh = false
		st.seq++
		sink.Push(b)
	}
}

// reconnect drops the broken connection and redials the same address until it succeeds or ctx ends.
func (d *Device) reconnect(ctx context.Context, old *wsclient.Conn, bo *backoff.Backoff) (*wsclient.Conn, error) {
	d.mu.Lock()
	if d.conn == old {
		d.conn = nil
	}
	d.mu.Unlock()
	_ = old.Close()
	for {
		if err := d.opts.clock.Sleep(ctx, bo.Next()); err != nil {
			return nil, err
		}
		conn, rate, err := d.dial(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		d.mu.Lock()
		if d.closed || ctx.Err() != nil {
			d.mu.Unlock()
			_ = conn.Close()
			return nil, context.Canceled
		}
		// Another rate: wait for the server to offer what the stream was built for.
		if rate != d.Rate() || d.beginLocked(conn) != nil {
			d.mu.Unlock()
			_ = conn.Close()
			continue
		}
		d.conn = conn
		d.mu.Unlock()
		d.reconnects.Add(1)
		return conn, nil
	}
}
