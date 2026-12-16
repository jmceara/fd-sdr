// Written from facts of the SDR++ server's network interface (message numbers, field widths, message order) as of
// its revision of December 2026; no SDR++ source was copied or ported.

// Package sdrpp is a pure-Go client of an SDR++ server ("sdrpp --server", TCP port 5259), as a driver.Device
// chosen by URL "sdrpp://host:5259". The SDR++ server interface has no published specification; this client
// was written from a restatement of its interface facts (packet and command numbers, field widths, message
// order) and contains no SDR++ code. The server takes one client, owns the sample rate and the gain (they are
// widgets of its own interface), and streams scaled integer or float samples; the client asks for 16-bit
// samples without compression, delivers cf32 blocks and reconnects by itself (1 s → 30 s with jitter).
package sdrpp

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/internal/backoff"
)

// DefaultPort is the SDR++ server's listening port.
const DefaultPort = "5259"

const (
	defaultBlockSamples = 16384
	defaultDialTimeout  = 5 * time.Second
	defaultReadTimeout  = 5 * time.Second
	handshakePackets    = 16
)

// Options configures Open.
type Options struct {
	Addr string // "host:port", "host" (port 5259) or "sdrpp://host:port"
	// Samples is what the server sends (default Samples16; Samples8 halves the traffic, SamplesFloat doubles it).
	Samples     Samples
	DialTimeout time.Duration // default 5 s
	// ReadTimeout: no packet for this long means the link is lost (default 5 s); it also bounds writes and the
	// wait for a frequency acknowledgement.
	ReadTimeout time.Duration
	// NoReconnect ends the stream with driver.ErrLost at the first loss.
	NoReconnect bool
	BackoffMin  time.Duration // default 1 s
	BackoffMax  time.Duration // default 30 s
	// Dial replaces the TCP dialer (tests use net.Pipe).
	Dial func(ctx context.Context, addr string) (net.Conn, error)

	clock backoff.Clock // tests: no real sleeps
	seed  uint64
}

// Device is one SDR++ server connection. It implements driver.Device.
type Device struct {
	opts Options
	addr string
	pool *driver.Pool

	mu      sync.Mutex // connection, centre and lifecycle
	conn    net.Conn
	center  int64
	started bool
	closed  bool
	cancel  context.CancelFunc
	done    chan struct{}

	rate       atomic.Int64
	retune     atomic.Bool
	reconnects atomic.Uint64
	refused    atomic.Uint64 // error packets and packets the client did not ask for
	err        atomic.Pointer[error]
}

var _ driver.Device = (*Device)(nil)

// ParseAddr turns "sdrpp://host:port", "host:port" or "host" into "host:port".
func ParseAddr(s string) (string, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "sdrpp://")
	s = strings.TrimSuffix(s, "/")
	if s == "" {
		return "", errors.New("sdrpp: empty address")
	}
	if host, port, err := net.SplitHostPort(s); err == nil {
		if host == "" || port == "" {
			return "", fmt.Errorf("sdrpp: bad address %q", s)
		}
		return s, nil
	}
	host := strings.Trim(s, "[]")
	if strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return "", fmt.Errorf("sdrpp: bad address %q", s)
	}
	return net.JoinHostPort(host, DefaultPort), nil
}

// Open connects, waits for the server's sample rate and asks for the sample type without compression. A
// server that already has a client gives driver.ErrBusy, an unreachable one driver.ErrNotFound, another
// protocol ErrProtocol.
func Open(ctx context.Context, o Options) (*Device, error) {
	addr, err := ParseAddr(o.Addr)
	if err != nil {
		return nil, err
	}
	if _, ok := o.Samples.wire(); !ok {
		return nil, fmt.Errorf("sdrpp: unknown sample choice %d", o.Samples)
	}
	if o.DialTimeout == 0 {
		o.DialTimeout = defaultDialTimeout
	}
	if o.ReadTimeout == 0 {
		o.ReadTimeout = defaultReadTimeout
	}
	if o.clock == nil {
		o.clock = backoff.Real{}
	}
	d := &Device{opts: o, addr: addr, pool: driver.NewPool(defaultBlockSamples * driver.FormatCF32.BytesPerSample())}
	conn, err := d.dial(ctx)
	if err != nil {
		return nil, err
	}
	d.conn = conn
	return d, nil
}

// dial opens one connection, reads until the server's sample rate and sends the sample settings.
func (d *Device) dial(ctx context.Context) (net.Conn, error) {
	dctx, cancel := context.WithTimeout(ctx, d.opts.DialTimeout)
	defer cancel()
	var conn net.Conn
	var err error
	if d.opts.Dial != nil {
		conn, err = d.opts.Dial(dctx, d.addr)
	} else {
		var nd net.Dialer
		conn, err = nd.DialContext(dctx, "tcp", d.addr)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: sdrpp %s: %v", driver.ErrNotFound, d.addr, err)
	}
	fail := func(err error) (net.Conn, error) {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(d.opts.DialTimeout))
	haveRate := false
	for i := 0; i < handshakePackets && !haveRate; i++ {
		h, body, err := d.readPacket(conn)
		if err != nil {
			return fail(fmt.Errorf("%w: sdrpp %s: no sample rate from the server: %v", ErrProtocol, d.addr, err))
		}
		if h.kind != pktCommand || len(body) < commandBytes {
			continue
		}
		switch binary.LittleEndian.Uint32(body) {
		case cmdDisconnect:
			return fail(fmt.Errorf("%w: sdrpp %s: the server already has a client", driver.ErrBusy, d.addr))
		case cmdSetSampleRate:
			if err := d.takeRate(body[commandBytes:]); err != nil {
				return fail(err)
			}
			haveRate = true
		}
	}
	if !haveRate {
		return fail(fmt.Errorf("%w: sdrpp %s: no sample rate from the server", ErrProtocol, d.addr))
	}
	wire, _ := d.opts.Samples.wire()
	if err := d.write(conn, command(cmdSetSampleType, []byte{byte(wire)}), command(cmdSetCompress, []byte{0})); err != nil {
		return fail(err)
	}
	return conn, nil
}

// takeRate stores the rate a SET_SAMPLERATE carried; a change marks the next block Retuned.
func (d *Device) takeRate(arg []byte) error {
	if len(arg) != 8 {
		return fmt.Errorf("%w: sample rate of %d bytes", ErrProtocol, len(arg))
	}
	r := math.Float64frombits(binary.LittleEndian.Uint64(arg))
	if !(r >= 1 && r <= 1e9) {
		return fmt.Errorf("%w: sample rate %g", ErrProtocol, r)
	}
	if old := d.rate.Swap(int64(math.Round(r))); old != 0 && old != int64(math.Round(r)) {
		d.retune.Store(true)
	}
	return nil
}

// readPacket reads one packet (the body is a fresh slice).
func (d *Device) readPacket(conn net.Conn) (header, []byte, error) {
	var hb [headerBytes]byte
	if _, err := io.ReadFull(conn, hb[:]); err != nil {
		return header{}, nil, err
	}
	h, err := parseHeader(hb[:])
	if err != nil {
		return header{}, nil, err
	}
	body := make([]byte, h.body)
	if _, err := io.ReadFull(conn, body); err != nil {
		return header{}, nil, err
	}
	return h, body, nil
}

// write sends packets back to back.
func (d *Device) write(conn net.Conn, pkts ...[]byte) error {
	for _, p := range pkts {
		_ = conn.SetWriteDeadline(time.Now().Add(d.opts.ReadTimeout))
		if _, err := conn.Write(p); err != nil {
			return fmt.Errorf("%w: sdrpp %s: command: %v", driver.ErrLost, d.addr, err)
		}
	}
	return nil
}

// tune sends the frequency and waits for its acknowledgement; only while no reader runs on conn.
func (d *Device) tune(conn net.Conn, hz int64) error {
	if err := d.write(conn, command(cmdSetFrequency, f64(float64(hz)))); err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Now().Add(d.opts.ReadTimeout))
	for {
		h, body, err := d.readPacket(conn)
		if err != nil {
			return fmt.Errorf("%w: sdrpp %s: no acknowledgement of the frequency: %v", driver.ErrLost, d.addr, err)
		}
		if len(body) < commandBytes {
			continue
		}
		cmd := binary.LittleEndian.Uint32(body)
		switch {
		case h.kind == pktCommandAck && cmd == cmdSetFrequency:
			return nil
		case h.kind == pktError:
			return fmt.Errorf("%w: sdrpp %s: the server refused %d Hz", ErrProtocol, d.addr, hz)
		case h.kind == pktCommand && cmd == cmdSetSampleRate:
			if err := d.takeRate(body[commandBytes:]); err != nil {
				return err
			}
		case h.kind == pktCommand && cmd == cmdDisconnect:
			return fmt.Errorf("%w: sdrpp %s: disconnected by the server", driver.ErrLost, d.addr)
		}
	}
}

// Pool exposes the block pool (dropped counter).
func (d *Device) Pool() *driver.Pool { return d.pool }

// Reconnects is how many times the link was re-established.
func (d *Device) Reconnects() uint64 { return d.reconnects.Load() }

// Refused counts the packets set aside: error answers and compressed blocks the client never asked for.
func (d *Device) Refused() uint64 { return d.refused.Load() }

// Rate is the sample rate the server streams.
func (d *Device) Rate() int { return int(d.rate.Load()) }

// Info identifies the receiver by its address.
func (d *Device) Info() driver.Info {
	return driver.Info{Driver: "sdrpp", ID: "sdrpp-" + d.addr, Serial: d.addr, Name: "SDR++ server " + d.addr}
}

// Capabilities: one rate, the server's; the tuning range (left 0, unknown) depends on the source chosen on
// the server, which the protocol does not say.
func (d *Device) Capabilities() driver.Capabilities {
	return driver.Capabilities{SampleRates: []int{d.Rate()}, Formats: []driver.Format{driver.FormatCF32}, AutoGain: true}
}

// SetCenter tunes the server. Before Start it waits for the acknowledgement; while streaming the reader
// takes it, and the next block is marked Retuned.
func (d *Device) SetCenter(hz int64) error {
	if hz <= 0 {
		return fmt.Errorf("sdrpp: %d Hz is not a frequency", hz)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("sdrpp: device closed")
	}
	d.center = hz
	d.retune.Store(true)
	switch {
	case d.conn == nil:
		return nil // reconnecting: the centre is sent on connect
	case d.started:
		if err := d.write(d.conn, command(cmdSetFrequency, f64(float64(hz)))); err != nil {
			_ = d.conn.Close()
			return err
		}
		return nil
	}
	return d.tune(d.conn, hz)
}

// SetSampleRate accepts only the server's rate: the rate is a widget of the server's own interface.
func (d *Device) SetSampleRate(rate int) error {
	if rate == d.Rate() {
		return nil
	}
	return fmt.Errorf("sdrpp: the server streams %d samples/s; its rate is chosen on the server", d.Rate())
}

// SetGain: only automatic (the gain belongs to the server's operator).
func (d *Device) SetGain(g driver.GainSpec) error {
	if g.Mode == driver.GainAuto {
		return nil
	}
	return driver.Unavailable("the SDR++ server's gain is set on the server")
}

// SetPPM is not part of the protocol.
func (d *Device) SetPPM(ppm int) error {
	if ppm == 0 {
		return nil
	}
	return driver.Unavailable("the SDR++ server has no frequency correction")
}

// SetBiasTee is not part of the protocol.
func (d *Device) SetBiasTee(on bool) error {
	if !on {
		return nil
	}
	return driver.Unavailable("the SDR++ server cannot switch the antenna feed")
}

// Start asks the server to stream and launches the reader.
func (d *Device) Start(ctx context.Context, sink driver.Sink) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("sdrpp: device closed")
	}
	if d.started {
		return driver.ErrBusy
	}
	if err := d.write(d.conn, command(cmdStart, nil)); err != nil {
		return err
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

// Close stops the stream, waits for the reader and closes the connection.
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

func (d *Device) run(ctx context.Context, sink driver.Sink, conn net.Conn, done chan struct{}) {
	defer close(done)
	defer func() {
		if r := recover(); r != nil {
			d.fail(fmt.Errorf("%w: sdrpp %s: reader panic: %v", driver.ErrLost, d.addr, r))
		}
	}()
	var seq uint64
	fresh := true // the first block of a connection: Retuned
	for {
		if ctx.Err() != nil {
			return
		}
		err := d.readOne(conn, sink, &seq, &fresh)
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if d.opts.NoReconnect {
			d.fail(fmt.Errorf("%w: sdrpp %s: %v", driver.ErrLost, d.addr, err))
			return
		}
		var rerr error
		conn, rerr = d.reconnect(ctx, conn)
		if rerr != nil {
			return // closed or cancelled
		}
		seq++ // leave one Seq out: consumers see the gap
		fresh = true
	}
}

// readOne reads and handles one packet; an error means the connection is unusable.
func (d *Device) readOne(conn net.Conn, sink driver.Sink, seq *uint64, fresh *bool) error {
	_ = conn.SetReadDeadline(time.Now().Add(d.opts.ReadTimeout))
	h, body, err := d.readPacket(conn)
	if err != nil {
		return err
	}
	switch h.kind {
	case pktBaseband:
		s, err := parseSamples(body)
		if err != nil {
			return err
		}
		d.deliver(s, sink, seq, fresh)
	case pktCommand:
		if len(body) < commandBytes {
			return fmt.Errorf("%w: short command", ErrProtocol)
		}
		switch binary.LittleEndian.Uint32(body) {
		case cmdSetSampleRate:
			return d.takeRate(body[commandBytes:])
		case cmdDisconnect:
			return fmt.Errorf("%w: disconnected by the server", driver.ErrLost)
		}
	case pktCommandAck:
	default: // error answers, compressed blocks never asked for, unknown kinds
		d.refused.Add(1)
	}
	return nil
}

// deliver cuts one baseband packet into pooled cf32 blocks.
func (d *Device) deliver(s samples, sink driver.Sink, seq *uint64, fresh *bool) {
	const per = defaultBlockSamples
	for i := 0; i < s.n; {
		n := min(per, s.n-i)
		b := d.pool.Get()
		b.Samples = b.Samples[:8*n]
		s.toCF32(b.Samples, i, n)
		b.Format = driver.FormatCF32
		b.Seq = *seq
		b.CaptureNs = time.Now().UnixNano()
		d.mu.Lock()
		b.Center = d.center
		d.mu.Unlock()
		b.Rate = d.Rate()
		b.Retuned = d.retune.Swap(false) || *fresh
		*fresh = false
		*seq++
		i += n
		sink.Push(b)
	}
}

func (d *Device) fail(err error) { d.err.CompareAndSwap(nil, &err) }

// reconnect drops the broken connection and redials the same address with back-off until it succeeds or
// ctx ends; the centre is tuned again and the stream restarted.
func (d *Device) reconnect(ctx context.Context, old net.Conn) (net.Conn, error) {
	d.mu.Lock()
	if d.conn == old {
		d.conn = nil
	}
	d.mu.Unlock()
	_ = old.Close()
	bo := backoff.New(backoff.Policy{Initial: d.opts.BackoffMin, Max: d.opts.BackoffMax}, d.opts.seed)
	for {
		if err := d.opts.clock.Sleep(ctx, bo.Next()); err != nil {
			return nil, err
		}
		conn, err := d.dial(ctx)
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
		err = nil
		if d.center > 0 {
			err = d.tune(conn, d.center)
		}
		if err == nil {
			err = d.write(conn, command(cmdStart, nil))
		}
		if err != nil {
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
