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

	"github.com/jmceara/fd-sdr/autogain"
	"github.com/jmceara/fd-sdr/driver"
)

// GainMode is how a Receiver sets the gain.
type GainMode uint8

// Gain modes.
const (
	GainAuto  GainMode = iota // highest gain, stepped down while the converter overloads (package autogain)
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
	Demod   Config
	Gain    Gain
	PPM     int
	BiasTee bool // powers the antenna port: only with an amplifier that wants it
	// Lossless makes the device wait for the demodulator instead of dropping
	// blocks. For files; a real receiver cannot wait.
	Lossless bool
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
	auto   *autogain.Controller
	stream time.Duration

	mu    sync.Mutex
	stats ReceiverStats
}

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
	if _, err := NewDemodulator(cfg.Demod, nil); err != nil {
		return nil, err
	}
	r := &Receiver{dev: dev, cfg: cfg, emit: emit, in: make(chan *driver.Block, queueBlocks), quit: make(chan struct{})}
	r.stats.Rate = rate
	if err := dev.SetSampleRate(rate); err != nil {
		return nil, fmt.Errorf("adsb: sample rate %d: %w", rate, err)
	}
	if err := dev.SetCenter(FrequencyHz); err != nil {
		return nil, fmt.Errorf("adsb: tune to 1090 MHz: %w", err)
	}
	if err := r.setGain(caps); err != nil {
		return nil, fmt.Errorf("adsb: gain: %w", err)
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
	r.stats.GainDB = math.NaN()
	if (g.Mode == GainAuto || g.Mode == GainMax) && len(caps.GainsDB) == 0 {
		g.Mode = GainAGC // no table to choose from
	}
	switch g.Mode {
	case GainAGC:
		return r.dev.SetGain(driver.GainSpec{Mode: driver.GainAuto})
	case GainAuto, GainMax:
		g.DB = slices.Max(caps.GainsDB)
		if g.Mode == GainAuto {
			r.auto = autogain.New(caps.GainsDB, g.DB)
		}
	}
	r.stats.GainDB = g.DB
	return r.dev.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: g.DB})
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
	if r.demod == nil {
		cfg := r.cfg.Demod
		cfg.Format, cfg.Rate = b.Format, b.Rate
		d, err := NewDemodulator(cfg, r.emit)
		if err != nil {
			return err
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
	r.steerGain(b)
	r.publish()
	return nil
}

// steerGain lets the controller look at one block in four.
func (r *Receiver) steerGain(b *driver.Block) {
	if r.auto == nil || b.Format != driver.FormatCU8 {
		return
	}
	if b.Seq%4 == 0 {
		clipped, power := autogain.Stats(b.Samples)
		r.auto.Observe(clipped, len(b.Samples), power)
	}
	if db, step := r.auto.Decide(r.stream); step {
		if err := r.dev.SetGain(driver.GainSpec{Mode: driver.GainDB, DB: db}); err != nil {
			r.auto = nil // the device refuses: keep what it has
			return
		}
		r.mu.Lock()
		r.stats.GainDB = db
		r.mu.Unlock()
	}
}

func (r *Receiver) publish() {
	s := r.demod.Stats()
	r.mu.Lock()
	r.stats.Stats, r.stats.Rate = s, r.cfg.Demod.Rate
	r.mu.Unlock()
}
