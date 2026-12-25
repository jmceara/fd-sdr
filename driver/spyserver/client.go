// Package spyserver is a pure-Go client of a SpyServer (RTL-SDR, Airspy or Airspy HF+ served over TCP), as a
// driver.Device chosen by "spyserver://host:5555". The server decimates: the sample rates are the ones it
// offers. One client controls the receiver; the others are read-only and receive the band the controller chose,
// which Block.Center reports. The device reconnects to the same address on its own and re-sends its settings.
package spyserver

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

// DefaultPort is SpyServer's listening port.
const DefaultPort = "5555"

const (
	defaultBlockBytes  = 64 * 1024
	defaultDialTimeout = 8 * time.Second
	defaultReadTimeout = 8 * time.Second
	defaultPingEvery   = 2 * time.Second
	handshakeMessages  = 16
)

// ErrReadOnly means another client controls the receiver and the change asked for is outside what a
// read-only client may choose.
var ErrReadOnly = errors.New("spyserver: another client controls the receiver")

// Options configures Open.
type Options struct {
	Addr string // "host:port", "host" (port 5555) or "spyserver://host:port"
	// Rate asks for the lowest offered sample rate that is at least this (default 2 MS/s).
	Rate int
	// PickRate, when set, chooses one of the offered rates (highest first) instead of Rate; 0 keeps Rate's rule.
	PickRate func(rates []int) int
	// CU8 asks for 8-bit samples (half the network traffic) instead of 16-bit ones.
	CU8 bool
	// ClientName is sent to the server in HELLO (default "fd-sdr").
	ClientName  string
	DialTimeout time.Duration // default 8 s
	ReadTimeout time.Duration // no data for this long means the link is lost (default 8 s)
	// NoReconnect ends the stream with driver.ErrLost at the first loss.
	NoReconnect bool
	BackoffMin  time.Duration // default 1 s
	BackoffMax  time.Duration // default 30 s
	// Dial replaces the TCP dialer (tests use net.Pipe).
	Dial func(ctx context.Context, addr string) (net.Conn, error)

	clock     backoff.Clock // tests: no real sleeps
	pingEvery time.Duration
}

// Device is one SpyServer connection. It implements driver.Device.
type Device struct {
	opts Options
	addr string
	pool *driver.Pool

	mu        sync.Mutex // connection, settings and lifecycle
	conn      net.Conn
	info      DeviceInfo
	sync      ClientSync
	decim     uint32
	format    uint32
	center    uint32 // the centre asked for (0: none yet)
	gain      int    // the gain index asked for (-1: none)
	streaming bool
	started   bool
	closed    bool
	cancel    context.CancelFunc
	done      chan struct{}

	wmu    sync.Mutex // one command on the wire at a time
	retune atomic.Bool
	lost   atomic.Uint64
	err    atomic.Pointer[error]
}

var _ driver.Device = (*Device)(nil)

// ParseAddr turns "spyserver://host:port", "sdr://host:port", "host:port" or "host" into "host:port".
func ParseAddr(s string) (string, error) {
	s = strings.TrimSpace(s)
	for _, p := range []string{"spyserver://", "sdr://"} {
		s = strings.TrimPrefix(s, p)
	}
	s = strings.TrimSuffix(s, "/")
	if s == "" {
		return "", errors.New("spyserver: empty address")
	}
	if host, port, err := net.SplitHostPort(s); err == nil {
		if host == "" || port == "" {
			return "", fmt.Errorf("spyserver: bad address %q", s)
		}
		return s, nil
	}
	host := strings.Trim(s, "[]")
	if strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return "", fmt.Errorf("spyserver: bad address %q", s)
	}
	return net.JoinHostPort(host, DefaultPort), nil
}

// Open connects and does the handshake. A server with no room or no receiver gives driver.ErrBusy, an
// unreachable one driver.ErrNotFound, another protocol ErrProtocol.
func Open(ctx context.Context, o Options) (*Device, error) {
	addr, err := ParseAddr(o.Addr)
	if err != nil {
		return nil, err
	}
	if o.ClientName == "" {
		o.ClientName = "fd-sdr"
	}
	if o.DialTimeout == 0 {
		o.DialTimeout = defaultDialTimeout
	}
	if o.ReadTimeout == 0 {
		o.ReadTimeout = defaultReadTimeout
	}
	if o.pingEvery == 0 {
		o.pingEvery = defaultPingEvery
	}
	if o.clock == nil {
		o.clock = backoff.Real{}
	}
	d := &Device{opts: o, addr: addr, pool: driver.NewPool(defaultBlockBytes), gain: -1}
	conn, info, sync, err := d.dial(ctx)
	if err != nil {
		return nil, err
	}
	d.conn, d.info, d.sync = conn, info, sync
	d.format = fmtInt16
	if o.CU8 {
		d.format = fmtUint8
	}
	if info.ForcedFormat != fmtNone {
		d.format = info.ForcedFormat
	}
	if d.format == fmtInt24 {
		_ = conn.Close()
		return nil, driver.Unavailable("the server only streams 24-bit samples")
	}
	d.decim = d.chooseDecimation(info)
	if err := d.write(conn, setSetting(setStreamingMode, streamModeIQOnly), setSetting(setIQFormat, d.format), setSetting(setIQDecimation, d.decim)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return d, nil
}

// chooseDecimation applies PickRate, or takes the lowest rate that is at least Rate (else the highest).
func (d *Device) chooseDecimation(info DeviceInfo) uint32 {
	rates := info.Rates()
	if d.opts.PickRate != nil {
		if want := d.opts.PickRate(rates); want > 0 {
			for i, r := range rates {
				if r == want {
					return info.MinDecimation + uint32(i)
				}
			}
		}
	}
	want := d.opts.Rate
	if want == 0 {
		want = 2_000_000
	}
	best := 0
	for i, r := range rates {
		if r >= want {
			best = i
		}
	}
	return info.MinDecimation + uint32(best)
}

// dial opens one connection, says HELLO and reads until the device information and the client sync arrived.
func (d *Device) dial(ctx context.Context) (net.Conn, DeviceInfo, ClientSync, error) {
	var info DeviceInfo
	var sync ClientSync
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
		return nil, info, sync, fmt.Errorf("%w: spyserver %s: %v", driver.ErrNotFound, d.addr, err)
	}
	fail := func(err error) (net.Conn, DeviceInfo, ClientSync, error) {
		_ = conn.Close()
		return nil, info, sync, err
	}
	if err := d.write(conn, hello(d.opts.ClientName)); err != nil {
		return fail(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(d.opts.DialTimeout))
	var haveInfo, haveSync bool
	var head [headerBytes]byte
	for i := 0; i < handshakeMessages && !(haveInfo && haveSync); i++ {
		if _, err := io.ReadFull(conn, head[:]); err != nil {
			return fail(fmt.Errorf("%w: spyserver %s: the server offered no receiver: %v", driver.ErrBusy, d.addr, err))
		}
		h, err := parseHeader(head[:])
		if err != nil {
			return fail(err)
		}
		body := make([]byte, h.body)
		if _, err := io.ReadFull(conn, body); err != nil {
			return fail(fmt.Errorf("%w: spyserver %s: %v", driver.ErrBusy, d.addr, err))
		}
		switch h.kind {
		case msgDeviceInfo:
			if info, err = parseDeviceInfo(body); err != nil {
				return fail(err)
			}
			if info.Type == 0 {
				return fail(fmt.Errorf("%w: spyserver %s: no receiver available now", driver.ErrBusy, d.addr))
			}
			haveInfo = true
		case msgClientSync:
			if sync, err = parseClientSync(body); err != nil {
				return fail(err)
			}
			haveSync = true
		}
	}
	if !haveInfo || !haveSync {
		return fail(fmt.Errorf("%w: spyserver %s: no device information", ErrProtocol, d.addr))
	}
	return conn, info, sync, nil
}

// write sends commands back to back.
func (d *Device) write(conn net.Conn, cmds ...[]byte) error {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	for _, c := range cmds {
		_ = conn.SetWriteDeadline(time.Now().Add(d.opts.ReadTimeout))
		if _, err := conn.Write(c); err != nil {
			return fmt.Errorf("%w: spyserver %s: command: %v", driver.ErrLost, d.addr, err)
		}
	}
	return nil
}

// commandLocked sends on the live connection, if any; a write failure closes it so the reader reconnects.
func (d *Device) commandLocked(cmds ...[]byte) error {
	if d.closed {
		return errors.New("spyserver: device closed")
	}
	if d.conn == nil {
		return nil // reconnecting: the settings are re-sent
	}
	if err := d.write(d.conn, cmds...); err != nil {
		_ = d.conn.Close()
		return err
	}
	return nil
}

// settingsLocked are the commands that bring a connection to what the device was asked for.
func (d *Device) settingsLocked() [][]byte {
	cmds := [][]byte{setSetting(setIQDecimation, d.decim)}
	if d.center > 0 && d.allowedLocked(d.center) {
		cmds = append(cmds, setSetting(setIQFrequency, d.center))
	}
	if d.gain >= 0 && d.sync.CanControl {
		cmds = append(cmds, setSetting(setGain, uint32(d.gain)))
	}
	return cmds
}

// allowedLocked says whether this client may ask for the centre hz.
func (d *Device) allowedLocked(hz uint32) bool {
	return d.sync.CanControl || (hz >= d.sync.MinIQCenter && hz <= d.sync.MaxIQCenter)
}

// DeviceInfo returns what the server said about its receiver.
func (d *Device) DeviceInfo() DeviceInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.info
}

// ReadOnly reports whether another client controls the receiver.
func (d *Device) ReadOnly() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return !d.sync.CanControl
}

// Lost counts the messages the server's numbering shows as lost on the way.
func (d *Device) Lost() uint64 { return d.lost.Load() }

// Pool exposes the block pool (dropped counter).
func (d *Device) Pool() *driver.Pool { return d.pool }

// Rate is the sample rate being streamed.
func (d *Device) Rate() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return int(d.info.MaxSampleRate >> d.decim)
}

// Info identifies the receiver by its address.
func (d *Device) Info() driver.Info {
	i := d.DeviceInfo()
	return driver.Info{Driver: "spyserver", ID: "spyserver-" + d.addr, Serial: fmt.Sprintf("%08x", i.Serial),
		Name: "SpyServer " + d.addr, Tuner: i.TypeName()}
}

// Capabilities come from the server's device information. The tuning range of a read-only client is what the
// server allows it now.
func (d *Device) Capabilities() driver.Capabilities {
	d.mu.Lock()
	defer d.mu.Unlock()
	f := driver.FormatCS16
	switch d.format {
	case fmtUint8:
		f = driver.FormatCU8
	case fmtFloat:
		f = driver.FormatCF32
	}
	low, high := d.info.MinFrequency, d.info.MaxFrequency
	if s := d.sync; !s.CanControl && s.MaxIQCenter >= s.MinIQCenter && s.MaxIQCenter > 0 {
		low, high = max(low, s.MinIQCenter), min(high, s.MaxIQCenter)
	}
	return driver.Capabilities{
		SampleRates: d.info.Rates(),
		FreqMinHz:   int64(low),
		FreqMaxHz:   int64(high),
		Formats:     []driver.Format{f},
		MaxSpanHz:   int(d.info.MaxBandwidth),
	}
}

// SetCenter asks for the centre of the stream. A read-only client may choose inside the band the server
// allows; outside it ErrReadOnly is returned.
func (d *Device) SetCenter(hz int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if hz < int64(d.info.MinFrequency) || hz > int64(d.info.MaxFrequency) {
		return fmt.Errorf("spyserver: %d Hz outside the receiver's range", hz)
	}
	if !d.allowedLocked(uint32(hz)) {
		return fmt.Errorf("%w: it is tuned elsewhere and %d Hz is out of reach", ErrReadOnly, hz)
	}
	d.center = uint32(hz)
	d.retune.Store(true)
	return d.commandLocked(setSetting(setIQFrequency, d.center))
}

// SetSampleRate chooses one of the offered rates; only before Start.
func (d *Device) SetSampleRate(rate int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, r := range d.info.Rates() {
		if r != rate {
			continue
		}
		dec := d.info.MinDecimation + uint32(i)
		if dec == d.decim {
			return nil
		}
		if d.started {
			return fmt.Errorf("%w: spyserver: stop the stream before changing the sample rate", driver.ErrBusy)
		}
		d.decim = dec
		return d.commandLocked(setSetting(setIQDecimation, dec))
	}
	return fmt.Errorf("spyserver: the server does not offer %d samples/s", rate)
}

// SetGain: automatic leaves the server's setting; GainIndex and GainDB choose the server's gain index (the
// protocol has no gains in dB). A read-only client changes nothing.
func (d *Device) SetGain(g driver.GainSpec) error {
	var idx int
	switch g.Mode {
	case driver.GainAuto:
		return nil
	case driver.GainIndex:
		idx = g.Index
	case driver.GainDB:
		idx = int(g.DB + 0.5)
	default:
		return driver.Unavailable("spyserver has no per-stage gains")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.gain = min(max(idx, 0), int(d.info.MaxGainIndex))
	if !d.sync.CanControl {
		return nil
	}
	return d.commandLocked(setSetting(setGain, uint32(d.gain)))
}

// SetPPM is not part of the protocol.
func (d *Device) SetPPM(ppm int) error {
	if ppm == 0 {
		return nil
	}
	return driver.Unavailable("spyserver has no frequency correction")
}

// SetBiasTee is not part of the protocol.
func (d *Device) SetBiasTee(on bool) error {
	if !on {
		return nil
	}
	return driver.Unavailable("spyserver cannot switch the antenna feed")
}

// Start asks the server to stream and launches the reader and the keep-alive.
func (d *Device) Start(ctx context.Context, sink driver.Sink) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("spyserver: device closed")
	}
	if d.started {
		return driver.ErrBusy
	}
	if err := d.commandLocked(setSetting(setStreamingEnabled, 1)); err != nil {
		return err
	}
	d.started, d.streaming = true, true
	ctx, d.cancel = context.WithCancel(ctx)
	d.done = make(chan struct{})
	go d.run(ctx, sink, d.conn, d.done)
	return nil
}

// Err reports why the stream ended on its own, or nil.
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

// stream is the state of one connection's reader.
type stream struct {
	seq     uint64 // of the next block
	last    uint32 // sequence number of the last IQ message
	have    bool
	samples int // bytes of the last IQ message
}

func (d *Device) run(ctx context.Context, sink driver.Sink, conn net.Conn, done chan struct{}) {
	defer close(done)
	defer func() {
		if r := recover(); r != nil {
			d.fail(fmt.Errorf("%w: spyserver %s: reader panic: %v", driver.ErrLost, d.addr, r))
		}
	}()
	stop := context.AfterFunc(ctx, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.conn != nil {
			_ = d.conn.Close()
		}
	})
	defer stop()
	pingCtx, endPing := context.WithCancel(ctx)
	pinged := make(chan struct{})
	go d.keepAlive(pingCtx, pinged)
	defer func() { endPing(); <-pinged }()

	st := &stream{}
	d.retune.Store(true) // the first block holds whatever the server had buffered
	for ctx.Err() == nil {
		if err := d.readMessage(conn, sink, st); err != nil {
			if ctx.Err() != nil {
				return
			}
			if d.opts.NoReconnect {
				d.fail(fmt.Errorf("%w: spyserver %s: %v", driver.ErrLost, d.addr, err))
				return
			}
			var rerr error
			if conn, rerr = d.reconnect(ctx, conn); rerr != nil {
				return
			}
			st = &stream{seq: st.seq + 1}
			d.retune.Store(true)
		}
	}
}

func (d *Device) keepAlive(ctx context.Context, done chan struct{}) {
	defer close(done)
	t := time.NewTicker(d.opts.pingEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.mu.Lock()
			conn := d.conn
			d.mu.Unlock()
			if conn != nil && d.write(conn, command(cmdPing, nil)) != nil {
				_ = conn.Close()
			}
		}
	}
}

// readMessage reads one message and acts on it.
func (d *Device) readMessage(conn net.Conn, sink driver.Sink, st *stream) error {
	var head [headerBytes]byte
	_ = conn.SetReadDeadline(time.Now().Add(d.opts.ReadTimeout))
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return err
	}
	h, err := parseHeader(head[:])
	if err != nil {
		return err
	}
	switch {
	case h.kind == msgClientSync && h.body >= clientSyncBytes && h.body <= 256:
		body := make([]byte, h.body)
		if _, err := io.ReadFull(conn, body); err != nil {
			return err
		}
		s, err := parseClientSync(body)
		if err != nil {
			return err
		}
		d.onSync(s)
		return nil
	case h.kind >= msgIQUint8 && h.kind <= msgIQFloat:
		return d.readIQ(conn, sink, st, h)
	}
	_, err = io.CopyN(io.Discard, conn, int64(h.body))
	return err
}

// onSync follows the server: a controller that moved, or control handed to us.
func (d *Device) onSync(s ClientSync) {
	d.mu.Lock()
	defer d.mu.Unlock()
	old := d.sync
	d.sync = s
	if !s.CanControl && s.IQCenter != old.IQCenter {
		d.retune.Store(true)
	}
	if s.CanControl && !old.CanControl {
		d.retune.Store(true)
		_ = d.commandLocked(d.settingsLocked()...)
	}
}

// readIQ turns one IQ message into blocks.
func (d *Device) readIQ(conn net.Conn, sink driver.Sink, st *stream, h header) error {
	d.mu.Lock()
	format, rate := d.format, int(d.info.MaxSampleRate>>d.decim)
	center := int64(d.center)
	if !d.sync.CanControl || center == 0 {
		center = int64(d.sync.IQCenter)
	}
	d.mu.Unlock()
	var f driver.Format
	var kind uint16
	switch format {
	case fmtUint8:
		f, kind = driver.FormatCU8, msgIQUint8
	case fmtInt16:
		f, kind = driver.FormatCS16, msgIQInt16
	default:
		f, kind = driver.FormatCF32, msgIQFloat
	}
	size := f.BytesPerSample()
	if h.kind != kind || int(h.body)%size != 0 {
		return fmt.Errorf("%w: IQ message of type %d and %d bytes", ErrProtocol, h.kind, h.body)
	}
	// Only IQ messages are numbered as one series (the server's other messages carry their own numbers).
	if st.have {
		if gap := h.sequence - st.last - 1; gap != 0 && gap < 1<<31 {
			d.lost.Add(uint64(gap))
			st.seq++ // consumers see the gap
		}
	}
	st.last, st.have = h.sequence, true
	for left := int(h.body); left > 0; {
		b := d.pool.Get()
		n := min(left, len(b.Samples))
		b.Samples = b.Samples[:n]
		_ = conn.SetReadDeadline(time.Now().Add(d.opts.ReadTimeout))
		if _, err := io.ReadFull(conn, b.Samples); err != nil {
			b.Release()
			return err
		}
		left -= n
		b.Format, b.Seq, b.CaptureNs = f, st.seq, time.Now().UnixNano()
		b.Center, b.Rate = center, rate
		b.Retuned = d.retune.Swap(false)
		st.seq++
		sink.Push(b)
	}
	return nil
}

func (d *Device) fail(err error) { d.err.CompareAndSwap(nil, &err) }

// reconnect drops the broken connection and redials with back-off until it succeeds or ctx ends.
func (d *Device) reconnect(ctx context.Context, old net.Conn) (net.Conn, error) {
	d.mu.Lock()
	if d.conn == old {
		d.conn = nil
	}
	d.mu.Unlock()
	_ = old.Close()
	bo := backoff.New(backoff.Policy{Initial: d.opts.BackoffMin, Max: d.opts.BackoffMax}, 0)
	for {
		if err := d.opts.clock.Sleep(ctx, bo.Next()); err != nil {
			return nil, err
		}
		conn, info, sync, err := d.dial(ctx)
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
		if d.decim < info.MinDecimation || d.decim > info.DecimationStages || (info.ForcedFormat != fmtNone && info.ForcedFormat != d.format) {
			d.mu.Unlock()
			_ = conn.Close()
			continue // the server changed: wait for it to offer what the stream was built for
		}
		d.info, d.sync = info, sync
		cmds := append([][]byte{setSetting(setStreamingMode, streamModeIQOnly), setSetting(setIQFormat, d.format)}, d.settingsLocked()...)
		cmds = append(cmds, setSetting(setStreamingEnabled, 1))
		if err := d.write(conn, cmds...); err != nil {
			d.mu.Unlock()
			_ = conn.Close()
			continue
		}
		d.conn = conn
		d.mu.Unlock()
		return conn, nil
	}
}
