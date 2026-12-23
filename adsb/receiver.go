package adsb

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

// GainMode is how a Receiver sets the gain.
type GainMode uint8

// Gain modes.
const (
	GainAuto  GainMode = iota // the best one the Adaptive controls find
	GainMax                   // highest gain
	GainAGC                   // the tuner decides
	GainFixed                 // Gain.DB
)

// Gain is a gain setting.
type Gain struct {
	Mode GainMode
	DB   float64
}

// ParseGain reads "auto" (also empty), "max", "agc" or a number of dB.
func ParseGain(s string) (Gain, error) {
	switch s {
	case "", "auto":
		return Gain{Mode: GainAuto}, nil
	case "max":
		return Gain{Mode: GainMax}, nil
	case "agc":
		return Gain{Mode: GainAGC}, nil
	}
	db, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(db) || math.IsInf(db, 0) {
		return Gain{}, fmt.Errorf("adsb: gain %q: want auto, max, agc or dB", s)
	}
	return Gain{Mode: GainFixed, DB: db}, nil
}

// ReceiverConfig of a Receiver.
type ReceiverConfig struct {
	// Demod: Format is taken from the device. Rate 0 is the best one the
	// device has.
	Demod Config
	Gain  Gain
	// Adaptive is how GainAuto works: DefaultAdaptive is a good start.
	Adaptive Adaptive
	// DigitalAGC lets the RTL2832 scale the samples (RTL-SDR only). It adds no
	// sensitivity and hides the levels from GainAuto.
	DigitalAGC bool
	// Frequency is the centre, 0 = FrequencyHz.
	Frequency int64
	PPM       int
	BiasTee   bool // powers the antenna port: only with an amplifier that wants it
	// Lossless makes the device wait for the demodulator instead of dropping
	// blocks. For files; a real receiver cannot wait.
	Lossless bool
	// Tap, if set, sees every block of samples before it is demodulated (a
	// spectrum display, a recorder). It runs on the goroutine of Run: it must
	// return at once and copy what it keeps, the block is reused after it.
	Tap func(*driver.Block)
}

// DefaultAdaptive is the range control alone, with all its defaults.
func DefaultAdaptive() Adaptive { return Adaptive{Range: true} }

// Check reports what is wrong with the settings that need no device to tell.
func (c ReceiverConfig) Check() error {
	_, demod := NewDemodulator(c.Demod, nil)
	_, adaptive := c.Adaptive.withDefaults()
	var freq error
	if c.Frequency != 0 && (c.Frequency < 1e6 || c.Frequency > 6e9) {
		freq = fmt.Errorf("adsb: frequency %d Hz: want 1 MHz to 6 GHz", c.Frequency)
	}
	return errors.Join(demod, adaptive, freq)
}

// ReceiverStats is the state of a Receiver.
type ReceiverStats struct {
	Stats
	Rate    int
	GainDB  float64 // NaN: the tuner decides
	Dropped uint64  // blocks the demodulator was too slow for
}

// queueBlocks is how many blocks may wait for the demodulator.
const queueBlocks = 32

// Receiver demodulates the stream of one device.
type Receiver struct {
	dev  driver.Device
	cfg  ReceiverConfig
	emit func(*Frame)

	in      chan *driver.Block
	quit    chan struct{} // closed when Run ends
	dropped atomic.Uint64

	// Of the Run goroutine.
	demod  *Demodulator
	gap    Gap
	auto   *steering
	stream time.Duration
	judged time.Duration // stream time of the last look at the levels

	gains   []float64 // the gain steps of the device
	updates chan update

	mu    sync.Mutex
	stats ReceiverStats
}

type update struct {
	cfg   ReceiverConfig
	reply chan error
}

// ErrRestart is returned by Update for a setting that only a new Receiver can
// take: the sample rate, or a lossless replay.
var ErrRestart = errors.New("adsb: this setting needs a new receiver")

// ErrNotRunning is returned by Update when Run is not there to apply it.
var ErrNotRunning = errors.New("adsb: the receiver is not running")

// NewReceiver tunes dev to 1090 MHz and applies the settings. The device stays
// the caller's to close. emit runs on the goroutine of Run.
func NewReceiver(dev driver.Device, cfg ReceiverConfig, emit func(*Frame)) (*Receiver, error) {
	caps := dev.Capabilities()
	rate, err := chooseRate(caps, cfg.Demod.Rate)
	if err != nil {
		return nil, err
	}
	cfg.Demod.Rate = rate
	// Say what is wrong with the settings before touching the device.
	if err := cfg.Check(); err != nil {
		return nil, err
	}
	cfg.Adaptive, _ = cfg.Adaptive.withDefaults()
	if cfg.Frequency == 0 {
		cfg.Frequency = FrequencyHz
	}
	r := &Receiver{dev: dev, cfg: cfg, emit: emit, in: make(chan *driver.Block, queueBlocks), quit: make(chan struct{}),
		gains: slices.Sorted(slices.Values(caps.GainsDB)), updates: make(chan update)}
	r.stats.Rate = rate
	if err := dev.SetSampleRate(rate); err != nil {
		return nil, fmt.Errorf("adsb: sample rate %d: %w", rate, err)
	}
	if err := dev.SetCenter(cfg.Frequency); err != nil {
		return nil, fmt.Errorf("adsb: tune to %.3f MHz: %w", float64(cfg.Frequency)/1e6, err)
	}
	if err := r.setGain(caps); err != nil {
		return nil, fmt.Errorf("adsb: gain: %w", err)
	}
	if cfg.DigitalAGC {
		agc, ok := dev.(interface{ SetRTLAGC(on bool) error })
		if !ok {
			return nil, errors.New("adsb: this receiver has no digital AGC")
		}
		if err := agc.SetRTLAGC(true); err != nil {
			return nil, fmt.Errorf("adsb: digital AGC: %w", err)
		}
	}
	if cfg.PPM != 0 {
		if err := dev.SetPPM(cfg.PPM); err != nil {
			return nil, fmt.Errorf("adsb: frequency correction: %w", err)
		}
	}
	if cfg.BiasTee {
		if err := dev.SetBiasTee(true); err != nil {
			return nil, fmt.Errorf("adsb: bias-tee: %w", err)
		}
	}
	return r, nil
}

func chooseRate(caps driver.Capabilities, want int) (int, error) {
	has := func(rate int) bool {
		if len(caps.SampleRates) > 0 {
			return slices.Contains(caps.SampleRates, rate)
		}
		return caps.RateMax == 0 || rate >= caps.RateMin && rate <= caps.RateMax
	}
	if want != 0 {
		return want, nil // the device says what is wrong with it
	}
	for _, rate := range []int{Rate24, Rate20} {
		if has(rate) {
			return rate, nil
		}
	}
	return 0, fmt.Errorf("adsb: the receiver has neither %d nor %d samples/s (it has %v)", Rate24, Rate20, caps.SampleRates)
}

func (r *Receiver) setGain(caps driver.Capabilities) error {
	g := r.cfg.Gain
	gain := math.NaN()
	defer func() {
		r.mu.Lock()
		r.stats.GainDB = gain
		r.mu.Unlock()
	}()
	if (g.Mode == GainAuto || g.Mode == GainMax) && len(caps.GainsDB) == 0 {
		g.Mode = GainAGC // no table to choose from
	}
	switch g.Mode {
	case GainAGC:
		return r.dev.SetGain(driver.GainSpec{Mode: driver.GainAuto})
	case GainMax:
		g.DB = slices.Max(caps.GainsDB)
	case GainAuto:
		c := newSteering(r.cfg.Adaptive, caps.GainsDB)
		if c == nil {
			return fmt.Errorf("no gain of this receiver is between the limits (it has %v)", caps.GainsDB)
		}
		if g.DB = c.gain(); c.active() {
			r.auto = c
		}
	}
	gain = g.DB
	return r.dev.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: g.DB})
}

// Gains lists the gain steps of the device in dB, ascending; nil when it has no
// table.
func (r *Receiver) Gains() []float64 { return slices.Clone(r.gains) }

// Update changes the settings of a running receiver: gain and its automatic
// controls, demodulator options, frequency, correction, bias-tee, digital AGC.
// The stream, the clock of the timestamps, the counters and the addresses heard
// are kept. Lossless and Tap are not changed; a Demod.Rate of 0 keeps the
// current one, another rate is ErrRestart. It waits until Run applied it. A
// setting the device refuses is returned as an error, and those before it in the
// order gain, frequency, correction, bias-tee stay applied.
func (r *Receiver) Update(ctx context.Context, cfg ReceiverConfig) error {
	u := update{cfg: cfg, reply: make(chan error, 1)}
	select {
	case r.updates <- u:
	case <-r.quit:
		return ErrNotRunning
	case <-ctx.Done():
		return ctx.Err()
	}
	return <-u.reply
}

// apply runs on the goroutine of Run.
func (r *Receiver) apply(cfg ReceiverConfig) error {
	old := r.cfg
	if cfg.Demod.Rate == 0 {
		cfg.Demod.Rate = old.Demod.Rate
	}
	if cfg.Demod.Rate != old.Demod.Rate || cfg.Lossless != old.Lossless {
		return ErrRestart
	}
	cfg.Demod.Format = old.Demod.Format // the stream's
	cfg.Tap = old.Tap
	if err := cfg.Check(); err != nil {
		return err
	}
	cfg.Adaptive, _ = cfg.Adaptive.withDefaults()
	if cfg.Frequency == 0 {
		cfg.Frequency = FrequencyHz
	}
	if cfg.Gain != old.Gain || cfg.Adaptive != old.Adaptive {
		r.cfg.Gain, r.cfg.Adaptive = cfg.Gain, cfg.Adaptive
		previous := r.auto
		r.auto = nil
		if err := r.setGain(r.dev.Capabilities()); err != nil {
			r.cfg.Gain, r.cfg.Adaptive, r.auto = old.Gain, old.Adaptive, previous
			return fmt.Errorf("adsb: gain: %w", err)
		}
		if r.auto != nil {
			r.auto.startAt(r.stream)
		}
		if r.demod != nil {
			r.demod.front.meter = nil
			if r.auto != nil {
				r.demod.front.meter = newMeter(r.cfg.Adaptive, r.demod.clk.perSample)
			}
		}
	}
	if cfg.Demod != old.Demod && r.demod != nil {
		r.demod.Flush()
		d, err := NewDemodulator(cfg.Demod, r.emit)
		if err != nil {
			return err
		}
		d.takeOver(r.demod)
		r.demod = d
	}
	r.cfg.Demod = cfg.Demod
	if cfg.Frequency != old.Frequency {
		if err := r.dev.SetCenter(cfg.Frequency); err != nil {
			return fmt.Errorf("adsb: tune to %.3f MHz: %w", float64(cfg.Frequency)/1e6, err)
		}
		r.cfg.Frequency = cfg.Frequency
	}
	if cfg.PPM != old.PPM {
		if err := r.dev.SetPPM(cfg.PPM); err != nil {
			return fmt.Errorf("adsb: frequency correction: %w", err)
		}
		r.cfg.PPM = cfg.PPM
	}
	if cfg.BiasTee != old.BiasTee {
		if err := r.dev.SetBiasTee(cfg.BiasTee); err != nil {
			return fmt.Errorf("adsb: bias-tee: %w", err)
		}
		r.cfg.BiasTee = cfg.BiasTee
	}
	if cfg.DigitalAGC != old.DigitalAGC {
		agc, ok := r.dev.(interface{ SetRTLAGC(on bool) error })
		if !ok {
			return errors.New("adsb: this receiver has no digital AGC")
		}
		if err := agc.SetRTLAGC(cfg.DigitalAGC); err != nil {
			return fmt.Errorf("adsb: digital AGC: %w", err)
		}
		r.cfg.DigitalAGC = cfg.DigitalAGC
	}
	return nil
}

// Stats returns a snapshot, at most one block old.
func (r *Receiver) Stats() ReceiverStats {
	r.mu.Lock()
	s := r.stats
	r.mu.Unlock()
	s.Dropped = r.dropped.Load()
	return s
}

// Push implements driver.Sink.
func (r *Receiver) Push(b *driver.Block) {
	if r.cfg.Lossless {
		select {
		case r.in <- b:
		case <-r.quit:
			b.Release()
		}
		return
	}
	select {
	case r.in <- b:
	default:
		r.dropped.Add(1)
		b.Release()
	}
}

// Run streams and demodulates until ctx ends (nil) or the device does (its
// error, or nil at the end of a file). It can run once.
func (r *Receiver) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer close(r.quit)
	if err := r.dev.Start(ctx, r); err != nil {
		return err
	}
	var done <-chan struct{}
	if d, ok := r.dev.(interface{ Done() <-chan struct{} }); ok {
		done = d.Done()
	}
	for {
		select {
		case b := <-r.in:
			if err := r.block(b); err != nil {
				return err
			}
		case u := <-r.updates:
			u.reply <- r.apply(u.cfg)
		case <-ctx.Done():
			r.drain(false)
			return nil
		case <-done:
			if err := r.drain(true); err != nil {
				return err
			}
			if e, ok := r.dev.(interface{ Err() error }); ok && !errors.Is(e.Err(), context.Canceled) {
				return e.Err()
			}
			return nil
		}
	}
}

// drain empties the queue after the stream ended.
func (r *Receiver) drain(decode bool) error {
	var err error
	for {
		select {
		case b := <-r.in:
			if !decode || err != nil {
				b.Release()
				continue
			}
			err = r.block(b)
		default:
			if r.demod != nil {
				r.demod.Flush()
				r.publish()
			}
			return err
		}
	}
}

func (r *Receiver) block(b *driver.Block) error {
	defer b.Release()
	if r.cfg.Tap != nil {
		r.cfg.Tap(b)
	}
	if r.demod == nil {
		cfg := r.cfg.Demod
		cfg.Format, cfg.Rate = b.Format, b.Rate
		d, err := NewDemodulator(cfg, r.emit)
		if err != nil {
			return err
		}
		if r.auto != nil {
			d.front.meter = newMeter(r.cfg.Adaptive, d.clk.perSample)
		}
		r.demod, r.cfg.Demod = d, cfg
	}
	if b.Format != r.cfg.Demod.Format || b.Rate != r.cfg.Demod.Rate {
		return fmt.Errorf("adsb: the stream changed to %v at %d samples/s", b.Format, b.Rate)
	}
	n := len(b.Samples) / b.Format.BytesPerSample()
	if missing, cut := r.gap.Next(b.Seq, b.CaptureNs, n, b.Rate); cut {
		r.demod.Skip(missing)
	}
	r.demod.Process(b.Samples)
	r.stream += time.Duration(n) * time.Second / time.Duration(b.Rate)
	r.steerGain()
	r.publish()
	return nil
}

// steerGain looks at the levels once per second of stream.
func (r *Receiver) steerGain() {
	if r.auto == nil || r.stream-r.judged < time.Second {
		return
	}
	l, ok := r.demod.front.meter.take(r.stream - r.judged)
	r.judged = r.stream
	if !ok || !r.auto.observe(r.stream, l) {
		return
	}
	db := r.auto.gain()
	if err := r.dev.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: db}); err != nil {
		r.auto, r.demod.front.meter = nil, nil // the device refuses: keep what it has
		return
	}
	r.demod.front.meter.discard()
	r.mu.Lock()
	r.stats.GainDB = db
	r.mu.Unlock()
}

func (r *Receiver) publish() {
	s := r.demod.Stats()
	r.mu.Lock()
	r.stats.Stats, r.stats.Rate = s, r.cfg.Demod.Rate
	r.mu.Unlock()
}
