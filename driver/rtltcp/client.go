// Ported from SatWebReceiver crates/swr-sdr-hal/src/drivers/rtltcp/device.rs (relicensed under Apache-2.0 by its author).

// Package rtltcp is a pure-Go client of the public rtl_tcp protocol: a remote
// (or local) RTL-SDR served by the rtl_tcp program, as a driver.Device chosen
// by URL "rtl_tcp://host:1234". It reconnects to the same
// address on its own (1 s → 30 s with jitter) and re-sends every setting.
package rtltcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/internal/backoff"
)

// DefaultPort is rtl_tcp's listening port.
const DefaultPort = "1234"

const (
	defaultBlockBytes  = 64 * 1024
	defaultDialTimeout = 5 * time.Second
	defaultReadTimeout = 5 * time.Second
)

// Options configures Open.
type Options struct {
	Addr string // "host:port", "host" (port 1234) or "rtl_tcp://host:port"
	Rate int    // sample rate requested at connect (default 2.048 MS/s)
	// BlockBytes is the size of one block (default 64 KiB; even, so a block
	// always holds whole I,Q pairs).
	BlockBytes  int
	DialTimeout time.Duration // default 5 s
	// ReadTimeout: no data for this long means the link is lost (default 5 s).
	// It also bounds command writes.
	ReadTimeout time.Duration
	// NoReconnect ends the stream with ErrLost at the first loss instead of
	// redialling the same address.
	NoReconnect bool
	BackoffMin  time.Duration // first reconnection wait (default 1 s)
	BackoffMax  time.Duration // longest wait (default 30 s)
	// Dial replaces the TCP dialer (tests use net.Pipe).
	Dial func(ctx context.Context, addr string) (net.Conn, error)

	clock backoff.Clock // tests: no real sleeps
	seed  uint64        // tests: reproducible jitter
}

// settings are re-sent after every reconnection, in this order.
type settings struct {
	ppm       int
	ppmSet    bool
	direct    int
	directSet bool
	gain      driver.GainSpec
	gainSet   bool
	agc       bool
	agcSet    bool
	bias      bool
	biasSet   bool
	offset    bool
	offsetSet bool
}

// Device is one rtl_tcp connection. It implements driver.Device.
type Device struct {
	opts Options
	addr string
	pool *driver.Pool

	mu      sync.Mutex // settings, conn, greeting and lifecycle
	conn    net.Conn
	greet   Greeting
	st      settings
	started bool
	closed  bool
	cancel  context.CancelFunc
	done    chan struct{}

	center     atomic.Int64
	rate       atomic.Int64
	retune     atomic.Bool
	reconnects atomic.Uint64
	err        atomic.Pointer[error]
}

var (
	_ driver.Device        = (*Device)(nil)
	_ driver.DirectSampler = (*Device)(nil)
)

// ParseAddr turns "rtl_tcp://host:port", "host:port" or "host" into "host:port".
func ParseAddr(s string) (string, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "rtl_tcp://")
	s = strings.TrimSuffix(s, "/")
	if s == "" {
		return "", errors.New("rtltcp: empty address")
	}
	if host, port, err := net.SplitHostPort(s); err == nil {
		if host == "" || port == "" {
			return "", fmt.Errorf("rtltcp: bad address %q", s)
		}
		return s, nil
	}
	host := strings.Trim(s, "[]")
	if strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return "", fmt.Errorf("rtltcp: bad address %q", s)
	}
	return net.JoinHostPort(host, DefaultPort), nil
}

// Open connects, reads the greeting and requests the sample rate. A peer
// that is not an rtl_tcp server gives ErrGreeting; an unreachable one an
// error matching driver.ErrNotFound.
func Open(ctx context.Context, o Options) (*Device, error) {
	addr, err := ParseAddr(o.Addr)
	if err != nil {
		return nil, err
	}
	if o.Rate == 0 {
		o.Rate = DefaultRate
	}
	if !validRate(o.Rate) {
		return nil, fmt.Errorf("rtltcp: sample rate %d outside 225001–300000 and 900001–3200000", o.Rate)
	}
	if o.BlockBytes == 0 {
		o.BlockBytes = defaultBlockBytes
	}
	if o.BlockBytes < 2 || o.BlockBytes%2 != 0 {
		return nil, fmt.Errorf("rtltcp: block size %d is not a positive even number", o.BlockBytes)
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
	d := &Device{opts: o, addr: addr, pool: driver.NewPool(o.BlockBytes)}
	d.rate.Store(int64(o.Rate))
	conn, g, err := d.dial(ctx)
	if err != nil {
		return nil, err
	}
	d.conn, d.greet = conn, g
	if err := d.send(conn, CmdSampleRate, uint32(o.Rate)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return d, nil
}

// dial opens one connection and reads the greeting.
func (d *Device) dial(ctx context.Context) (net.Conn, Greeting, error) {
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
		return nil, Greeting{}, fmt.Errorf("%w: rtl_tcp %s: %v", driver.ErrNotFound, d.addr, err)
	}
	var buf [GreetingBytes]byte
	_ = conn.SetReadDeadline(time.Now().Add(d.opts.ReadTimeout))
	if _, err := io.ReadFull(conn, buf[:]); err != nil {
		_ = conn.Close()
		return nil, Greeting{}, fmt.Errorf("%w: rtl_tcp %s: greeting: %v", driver.ErrLost, d.addr, err)
	}
	g, err := ParseGreeting(buf[:])
	if err != nil {
		_ = conn.Close()
		return nil, Greeting{}, err
	}
	return conn, g, nil
}

// send writes one command; the caller holds mu or owns conn exclusively.
func (d *Device) send(conn net.Conn, code byte, param uint32) error {
	b := EncodeCommand(code, param)
	_ = conn.SetWriteDeadline(time.Now().Add(d.opts.ReadTimeout))
	if _, err := conn.Write(b[:]); err != nil {
		return fmt.Errorf("%w: rtl_tcp %s: command 0x%02x: %v", driver.ErrLost, d.addr, code, err)
	}
	return nil
}

// commandLocked sends on the live connection, if any (the caller has already
// stored the setting). A write failure closes the connection so the reader
// reconnects and re-sends the stored settings.
func (d *Device) commandLocked(cmds ...[2]uint32) error {
	if d.closed {
		return errors.New("rtltcp: device closed")
	}
	if d.conn == nil {
		return nil // reconnecting: the stored settings are re-sent on connect
	}
	for _, c := range cmds {
		if err := d.send(d.conn, byte(c[0]), c[1]); err != nil {
			_ = d.conn.Close()
			return err
		}
	}
	return nil
}

// replayLocked sends the sample rate, the stored settings and the centre on a
// fresh connection.
func (d *Device) replayLocked(conn net.Conn) error {
	cmds := [][2]uint32{{uint32(CmdSampleRate), uint32(d.rate.Load())}}
	s := d.st
	if s.ppmSet {
		cmds = append(cmds, [2]uint32{uint32(CmdFreqCorrection), uint32(int32(s.ppm))})
	}
	if s.directSet {
		cmds = append(cmds, [2]uint32{uint32(CmdDirectSampling), uint32(s.direct)})
	}
	if s.offsetSet {
		cmds = append(cmds, [2]uint32{uint32(CmdOffsetTuning), boolParam(s.offset)})
	}
	if s.gainSet {
		cmds = append(cmds, gainCommands(s.gain)...)
	}
	if s.agcSet {
		cmds = append(cmds, [2]uint32{uint32(CmdRTLAGC), boolParam(s.agc)})
	}
	if s.biasSet {
		cmds = append(cmds, [2]uint32{uint32(CmdBiasTee), boolParam(s.bias)})
	}
	if c := d.center.Load(); c > 0 {
		cmds = append(cmds, [2]uint32{uint32(CmdFrequency), uint32(c)})
	}
	for _, c := range cmds {
		if err := d.send(conn, byte(c[0]), c[1]); err != nil {
			return err
		}
	}
	return nil
}

func gainCommands(g driver.GainSpec) [][2]uint32 {
	switch g.Mode {
	case driver.GainDB:
		tenths := int32(g.DB*10 + 0.5)
		if g.DB < 0 {
			tenths = int32(g.DB*10 - 0.5)
		}
		return [][2]uint32{{uint32(CmdGainMode), 1}, {uint32(CmdGain), uint32(tenths)}}
	case driver.GainIndex:
		return [][2]uint32{{uint32(CmdGainMode), 1}, {uint32(CmdGainIndex), uint32(g.Index)}}
	}
	return [][2]uint32{{uint32(CmdGainMode), 0}}
}

// Pool exposes the block pool (dropped counter).
func (d *Device) Pool() *driver.Pool { return d.pool }

// Reconnects is how many times the link was re-established.
func (d *Device) Reconnects() uint64 { return d.reconnects.Load() }

// Greeting returns the last greeting received.
func (d *Device) Greeting() Greeting {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.greet
}

// Info identifies the receiver by its address (identity = driver + address).
func (d *Device) Info() driver.Info {
	g := d.Greeting()
	return driver.Info{Driver: "rtltcp", ID: "rtltcp-" + d.addr, Serial: d.addr,
		Name: "rtl_tcp " + d.addr, Tuner: TunerName(g.Tuner)}
}

// Capabilities: the protocol reports only the tuner type and the number of
// gain steps, not their values, so GainsDB is empty; a dB request is sent in
// tenths and the server's librtlsdr snaps it to the nearest step.
func (d *Device) Capabilities() driver.Capabilities {
	g := d.Greeting()
	d.mu.Lock()
	direct := d.st.direct
	d.mu.Unlock()
	lo, hi := int64(1), int64(1<<32-1)
	switch {
	case direct != 0:
		lo, hi = 0, 28800000
	case g.Tuner == TunerR820T || g.Tuner == TunerR828D:
		lo, hi = 500000, 1766000000
	}
	return driver.Capabilities{
		SampleRates:  append([]int(nil), commonRates...),
		RateMin:      rateLowMin,
		RateMax:      rateHighMax,
		FreqMinHz:    lo,
		FreqMaxHz:    hi,
		Formats:      []driver.Format{driver.FormatCU8},
		AutoGain:     direct == 0,
		BiasTee:      true, // the command exists; an old server ignores it
		PPM:          true,
		PPMLimit:     1000,
		DirectSample: true,
	}
}

// SetCenter retunes; the next block is marked Retuned. Blocks already in
// flight on the network still carry the old frequency, which is why the
// consumer discards that block.
func (d *Device) SetCenter(hz int64) error {
	if hz <= 0 || hz > 1<<32-1 {
		return fmt.Errorf("rtltcp: %d Hz outside the protocol's u32 range", hz)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.center.Store(hz)
	d.retune.Store(true)
	return d.commandLocked([2]uint32{uint32(CmdFrequency), uint32(hz)})
}

// SetSampleRate changes the rate, also while streaming (the server applies it).
func (d *Device) SetSampleRate(rate int) error {
	if !validRate(rate) {
		return fmt.Errorf("rtltcp: sample rate %d outside 225001–300000 and 900001–3200000", rate)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rate.Store(int64(rate))
	d.retune.Store(true)
	return d.commandLocked([2]uint32{uint32(CmdSampleRate), uint32(rate)})
}

// SetGain: auto, dB (snapped by the server) or a gain-table index.
func (d *Device) SetGain(g driver.GainSpec) error {
	switch g.Mode {
	case driver.GainAuto, driver.GainDB:
	case driver.GainIndex:
		gc := d.Greeting().GainCount
		if g.Index < 0 || (gc > 0 && uint32(g.Index) >= gc) {
			return fmt.Errorf("rtltcp: gain index %d outside 0..%d", g.Index, int(gc)-1)
		}
	default:
		return driver.Unavailable("rtl_tcp has no per-stage gains")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.st.gain, d.st.gainSet = g, true
	return d.commandLocked(gainCommands(g)...)
}

// SetPPM sets the frequency correction.
func (d *Device) SetPPM(ppm int) error {
	if ppm < -1000 || ppm > 1000 {
		return fmt.Errorf("rtltcp: ppm %d outside ±1000", ppm)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.st.ppm, d.st.ppmSet = ppm, true
	return d.commandLocked([2]uint32{uint32(CmdFreqCorrection), uint32(int32(ppm))})
}

// SetBiasTee switches the server dongle's antenna feed (servers before
// osmocom 0.6 ignore the command).
func (d *Device) SetBiasTee(on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.st.bias, d.st.biasSet = on, true
	return d.commandLocked([2]uint32{uint32(CmdBiasTee), boolParam(on)})
}

// SetRTLAGC switches the RTL2832 digital AGC.
func (d *Device) SetRTLAGC(on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.st.agc, d.st.agcSet = on, true
	return d.commandLocked([2]uint32{uint32(CmdRTLAGC), boolParam(on)})
}

// SetDirectSampling selects the input: 0 tuner, 1 I-branch, 2 Q-branch.
func (d *Device) SetDirectSampling(mode int) error {
	if mode < 0 || mode > 2 {
		return fmt.Errorf("rtltcp: direct sampling mode %d not in 0..2", mode)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.st.direct, d.st.directSet = mode, true
	return d.commandLocked([2]uint32{uint32(CmdDirectSampling), uint32(mode)})
}

// DirectSamplingFor is the automatic input at a centre frequency
// (driver.DirectSampler), from the tuner the server greeted with.
func (d *Device) DirectSamplingFor(centerHz int64) int {
	if d.Greeting().Tuner == TunerR820T && centerHz < driver.DirectSamplingBelowHz {
		return driver.DirectQ
	}
	return driver.DirectOff
}

// SetOffsetTuning switches offset tuning (E4000 only; R82xx servers ignore it).
func (d *Device) SetOffsetTuning(on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.st.offset, d.st.offsetSet = on, true
	return d.commandLocked([2]uint32{uint32(CmdOffsetTuning), boolParam(on)})
}

// Start launches the reader goroutine and returns at once.
func (d *Device) Start(ctx context.Context, sink driver.Sink) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("rtltcp: device closed")
	}
	if d.started {
		return driver.ErrBusy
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
			d.fail(fmt.Errorf("%w: rtl_tcp %s: reader panic: %v", driver.ErrLost, d.addr, r))
		}
	}()
	var seq uint64
	fresh := true // the first block of a connection holds server-buffered samples: Retuned
	for {
		if ctx.Err() != nil {
			return
		}
		b := d.pool.Get()
		_ = conn.SetReadDeadline(time.Now().Add(d.opts.ReadTimeout))
		if _, err := io.ReadFull(conn, b.Samples); err != nil {
			b.Release()
			if ctx.Err() != nil {
				return
			}
			if d.opts.NoReconnect {
				d.fail(fmt.Errorf("%w: rtl_tcp %s: %v", driver.ErrLost, d.addr, err))
				return
			}
			var rerr error
			conn, rerr = d.reconnect(ctx, conn)
			if rerr != nil {
				return // closed or cancelled
			}
			seq++ // leave one Seq out: consumers see the gap
			fresh = true
			continue
		}
		b.Format = driver.FormatCU8
		b.Seq = seq
		b.CaptureNs = time.Now().UnixNano()
		b.Center = d.center.Load()
		b.Rate = int(d.rate.Load())
		b.Retuned = d.retune.Swap(false) || fresh
		fresh = false
		seq++
		sink.Push(b)
	}
}

func (d *Device) fail(err error) {
	d.err.CompareAndSwap(nil, &err)
}

// reconnect drops the broken connection and redials the same address with
// back-off until it succeeds or ctx ends.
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
		conn, g, err := d.dial(ctx)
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
		if err := d.replayLocked(conn); err != nil {
			d.mu.Unlock()
			_ = conn.Close()
			continue
		}
		d.conn, d.greet = conn, g
		d.mu.Unlock()
		d.reconnects.Add(1)
		return conn, nil
	}
}
