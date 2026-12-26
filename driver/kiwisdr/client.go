// Package kiwisdr is a pure-Go client of a KiwiSDR, a shortwave receiver (10 kHz to 30 MHz) shared over the
// network, as a driver.Device chosen by "kiwisdr://host:8073". Each connection takes one of the receiver's
// channels and gets a narrow I/Q stream, 12 kHz wide (20.25 kHz in one of the server's modes), tuned on its own.
// The device reconnects to the same address by itself (1 s → 30 s with jitter) and re-sends its settings.
//
// These receivers are lent by their owners: the client never asks the server to lift its time or inactivity
// limits, and a server that keeps dropping the connection is tried less and less often.
package kiwisdr

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/internal/backoff"
	"github.com/jmceara/fd-sdr/internal/wsclient"
)

// DefaultPort is the KiwiSDR's listening port.
const DefaultPort = "8073"

// Limits of the receiver.
const (
	FreqMinHz = 10_000
	FreqMaxHz = 30_000_000
	MaxGainDB = 120 // of the manual gain
)

const (
	defaultBlockBytes  = 4096 // twice the usual frame of 512 samples
	defaultDialTimeout = 10 * time.Second
	defaultReadTimeout = 8 * time.Second
	defaultKeepAlive   = 5 * time.Second
	defaultGrace       = 3 * time.Second
	defaultCenter      = 15_000_000
	defaultGainDB      = 50
	maxMessage         = 1 << 20 // the server sends its whole configuration in one MSG
	steadyAfter        = time.Minute
)

// Options configures Open.
type Options struct {
	Addr     string // "host:port", "host" (port 8073) or "kiwisdr://host:port"
	Password string // empty for a receiver open to everyone
	// ClientName is shown to the receiver's owner and users (default "fd-sdr").
	ClientName  string
	DialTimeout time.Duration // connection and handshake (default 10 s)
	// ReadTimeout: no message for this long means the link is lost (default 8 s). It also bounds writes.
	ReadTimeout time.Duration
	// NoReconnect ends the stream with driver.ErrLost at the first loss.
	NoReconnect bool
	BackoffMin  time.Duration // default 1 s
	BackoffMax  time.Duration // default 30 s
	// Dial replaces the TCP dialer (tests use net.Pipe).
	Dial func(ctx context.Context, addr string) (net.Conn, error)

	clock     backoff.Clock // tests: no real sleeps
	seed      uint64
	keepAlive time.Duration
	grace     time.Duration // for the answer to the password, once the rate is known
}

// Device is one connection to a KiwiSDR. It implements driver.Device.
type Device struct {
	opts Options
	addr string
	pool *driver.Pool

	mu      sync.Mutex // connection, settings and lifecycle
	conn    *wsclient.Conn
	center  int64
	auto    bool
	gain    int
	started bool
	closed  bool
	cancel  context.CancelFunc
	done    chan struct{}

	rate       atomic.Int64
	measured   atomic.Uint64 // bits of a float64
	smeter     atomic.Uint32
	retune     atomic.Bool
	reconnects atomic.Uint64
	lost       atomic.Uint64
	err        atomic.Pointer[error]
}

var _ driver.Device = (*Device)(nil)

// ParseAddr turns "kiwisdr://host:port", "host:port" or "host" into "host:port".
func ParseAddr(s string) (string, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "kiwisdr://")
	s = strings.TrimSuffix(s, "/")
	if s == "" {
		return "", errors.New("kiwisdr: empty address")
	}
	if host, port, err := net.SplitHostPort(s); err == nil {
		if host == "" || port == "" {
			return "", fmt.Errorf("kiwisdr: bad address %q", s)
		}
		return s, nil
	}
	host := strings.Trim(s, "[]")
	if strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return "", fmt.Errorf("kiwisdr: bad address %q", s)
	}
	return net.JoinHostPort(host, DefaultPort), nil
}

// Open connects, authenticates and learns the sample rate. A receiver with every channel taken, switched off by
// its owner, or that takes only one connection from each address and already has one from this one, gives
// driver.ErrBusy; a refused password ErrPassword; an unreachable address driver.ErrNotFound; another kind of
// server ErrProtocol.
func Open(ctx context.Context, o Options) (*Device, error) {
	addr, err := ParseAddr(o.Addr)
	if err != nil {
		return nil, err
	}
	if o.ClientName == "" {
		o.ClientName = "fd-sdr"
	}
	for _, d := range []struct {
		v   *time.Duration
		def time.Duration
	}{{&o.DialTimeout, defaultDialTimeout}, {&o.ReadTimeout, defaultReadTimeout}, {&o.keepAlive, defaultKeepAlive}, {&o.grace, defaultGrace}} {
		if *d.v == 0 {
			*d.v = d.def
		}
	}
	if o.clock == nil {
		o.clock = backoff.Real{}
	}
	d := &Device{opts: o, addr: addr, pool: driver.NewPool(defaultBlockBytes), center: defaultCenter, auto: true, gain: defaultGainDB}
	conn, rate, err := d.dial(ctx)
	if err != nil {
		return nil, err
	}
	d.conn = conn
	d.rate.Store(int64(rate))
	return d, nil
}

// dial opens one connection and reads until the rate is known and the password was judged.
func (d *Device) dial(ctx context.Context) (*wsclient.Conn, int, error) {
	dctx, cancel := context.WithTimeout(ctx, d.opts.DialTimeout)
	defer cancel()
	var nc net.Conn
	var err error
	if d.opts.Dial != nil {
		nc, err = d.opts.Dial(dctx, d.addr)
	} else {
		var nd net.Dialer
		nc, err = nd.DialContext(dctx, "tcp", d.addr)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("%w: kiwisdr %s: %v", driver.ErrNotFound, d.addr, err)
	}
	// The number in the path only tells the connections of a server apart.
	conn, err := wsclient.Handshake(dctx, nc, d.addr, fmt.Sprintf("/%d/SND", time.Now().UnixMilli()), maxMessage, d.opts.ReadTimeout)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: kiwisdr %s: %v", ErrProtocol, d.addr, err)
	}
	stop := context.AfterFunc(dctx, func() { _ = conn.Close() })
	rate, err := d.greet(conn)
	if !stop() && err == nil {
		err = fmt.Errorf("%w: kiwisdr %s: %v", driver.ErrLost, d.addr, dctx.Err())
	}
	if err != nil {
		_ = conn.Close()
		return nil, 0, err
	}
	return conn, rate, nil
}

// greet authenticates. Every known server answers the password with "badp", but not in a fixed order with the
// rate, so once the rate is known the answer is only waited for a short time.
func (d *Device) greet(conn *wsclient.Conn) (rate int, err error) {
	if err := d.write(conn, cmdAuth(d.opts.Password), cmdName(d.opts.ClientName)); err != nil {
		return 0, err
	}
	accepted := false
	_ = conn.SetReadDeadline(time.Now().Add(d.opts.DialTimeout))
	for rate == 0 || !accepted {
		if err := conn.Wait(); err != nil {
			var timeout net.Error
			if rate > 0 && errors.As(err, &timeout) && timeout.Timeout() {
				break
			}
			return 0, fmt.Errorf("%w: kiwisdr %s: no greeting from the server: %v", ErrProtocol, d.addr, err)
		}
		_, msg, err := conn.Read()
		if err != nil {
			return 0, fmt.Errorf("%w: kiwisdr %s: no greeting from the server: %v", ErrProtocol, d.addr, err)
		}
		if len(msg) < tagBytes || string(msg[:tagBytes]) != tagMsg {
			continue
		}
		r, ok, err := d.onMsg(msg[tagBytes:])
		if err != nil {
			return 0, err
		}
		accepted = accepted || ok
		if r > 0 && rate == 0 {
			rate = r
			_ = conn.SetReadDeadline(time.Now().Add(min(d.opts.grace, d.opts.DialTimeout)))
		}
	}
	return rate, nil
}

// onMsg acts on the fields of a MSG: refusals become errors, the nominal rate is returned (0: not there), and
// accepted is true when the server took the password.
func (d *Device) onMsg(body []byte) (rate int, accepted bool, err error) {
	for _, f := range parseMsg(body) {
		switch f.name {
		case "badp":
			if err := refusal(f.value); err != nil {
				return 0, false, fmt.Errorf("%w: kiwisdr %s", err, d.addr)
			}
			accepted = true
		case "too_busy":
			return 0, false, fmt.Errorf("%w: kiwisdr %s: every channel is taken", driver.ErrBusy, d.addr)
		case "down":
			if f.value != "0" {
				return 0, false, fmt.Errorf("%w: kiwisdr %s: switched off by its owner", driver.ErrBusy, d.addr)
			}
		case "audio_rate":
			r, err := parseRate(f.value)
			if err != nil {
				return 0, false, err
			}
			rate = int(math.Round(r))
		case "sample_rate":
			r, err := parseRate(f.value)
			if err != nil {
				return 0, false, err
			}
			d.measured.Store(math.Float64bits(r))
		}
	}
	return rate, accepted, nil
}

// write sends commands back to back.
func (d *Device) write(conn *wsclient.Conn, cmds ...string) error {
	for _, c := range cmds {
		if err := conn.WriteText(c); err != nil {
			return fmt.Errorf("%w: kiwisdr %s: command: %v", driver.ErrLost, d.addr, err)
		}
	}
	return nil
}

// commandLocked sends on the live stream, if any; a write failure closes it so the reader reconnects. Before
// Start and while reconnecting the settings only wait: beginLocked sends them all.
func (d *Device) commandLocked(cmd string) error {
	if d.closed {
		return errors.New("kiwisdr: device closed")
	}
	if d.conn == nil || !d.started {
		return nil
	}
	if err := d.write(d.conn, cmd); err != nil {
		_ = d.conn.Close()
		return err
	}
	return nil
}

// beginLocked sends every setting and asks for the stream.
func (d *Device) beginLocked(conn *wsclient.Conn) error {
	rate := d.Rate()
	return d.write(conn, cmdPlain, cmdNoSquelch, cmdTune(d.center, rate), cmdGain(d.auto, d.gain), cmdStart(rate), cmdKeepAlive)
}

// Pool exposes the block pool (dropped counter).
func (d *Device) Pool() *driver.Pool { return d.pool }

// Reconnects is how many times the link was re-established.
func (d *Device) Reconnects() uint64 { return d.reconnects.Load() }

// Lost counts the frames the server's numbering shows as lost on the way.
func (d *Device) Lost() uint64 { return d.lost.Load() }

// Rate is the nominal sample rate of the stream.
func (d *Device) Rate() int { return int(d.rate.Load()) }

// MeasuredRate is the sample rate the server measured against GPS, a few parts per million from Rate; 0 when it
// told none.
func (d *Device) MeasuredRate() float64 { return math.Float64frombits(d.measured.Load()) }

// SignalDBm is the server's signal strength in the passband, from its last frame.
func (d *Device) SignalDBm() float64 { return 0.1*float64(d.smeter.Load()) - 127 }

// Info identifies the receiver by its address.
func (d *Device) Info() driver.Info {
	return driver.Info{Driver: "kiwisdr", ID: "kiwisdr-" + d.addr, Serial: d.addr, Name: "KiwiSDR " + d.addr}
}

// Capabilities: one rate, the server's.
func (d *Device) Capabilities() driver.Capabilities {
	gains := make([]float64, MaxGainDB+1)
	for i := range gains {
		gains[i] = float64(i)
	}
	return driver.Capabilities{SampleRates: []int{d.Rate()}, FreqMinHz: FreqMinHz, FreqMaxHz: FreqMaxHz,
		Formats: []driver.Format{driver.FormatCS16}, GainsDB: gains, AutoGain: true}
}

// SetCenter retunes this connection's channel; the next block is marked Retuned. Blocks already on their way
// still carry the old frequency.
func (d *Device) SetCenter(hz int64) error {
	if hz < FreqMinHz || hz > FreqMaxHz {
		return fmt.Errorf("kiwisdr: %d Hz outside %d–%d", hz, FreqMinHz, FreqMaxHz)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.center = hz
	d.retune.Store(true)
	return d.commandLocked(cmdTune(hz, d.Rate()))
}

// SetSampleRate accepts only the server's rate, which its owner chose.
func (d *Device) SetSampleRate(rate int) error {
	if rate == d.Rate() {
		return nil
	}
	return fmt.Errorf("kiwisdr: the server streams %d samples/s; its rate is chosen on the server", d.Rate())
}

// SetGain: the server's AGC, or a manual gain from 0 to MaxGainDB. It only affects this connection.
func (d *Device) SetGain(g driver.GainSpec) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch g.Mode {
	case driver.GainAuto:
		d.auto = true
	case driver.GainDB:
		if math.IsNaN(g.DB) {
			return errors.New("kiwisdr: gain is not a number")
		}
		d.auto, d.gain = false, int(math.Round(min(max(g.DB, 0), MaxGainDB)))
	default:
		return driver.Unavailable("a KiwiSDR has one gain, in dB")
	}
	return d.commandLocked(cmdGain(d.auto, d.gain))
}

// SetPPM is not part of the protocol: the server corrects its oscillator with GPS.
func (d *Device) SetPPM(ppm int) error {
	if ppm == 0 {
		return nil
	}
	return driver.Unavailable("a KiwiSDR corrects its own frequency")
}

// SetBiasTee is not part of the protocol.
func (d *Device) SetBiasTee(on bool) error {
	if !on {
		return nil
	}
	return driver.Unavailable("a KiwiSDR cannot switch the antenna feed")
}
