// Package fake is a deterministic software receiver for tests: it emits a
// complex tone plus noise as CU8 blocks through the real driver interfaces.
package fake

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"git.jonis.com.br/jmaurin/fd-sdr/driver"
)

// Config tunes the generated signal and pacing.
type Config struct {
	ID           string
	Rate         int     // samples/s (default 2048000)
	BlockSamples int     // complex samples per block (default 16384)
	ToneHz       float64 // tone offset from the centre frequency
	ToneAmp      float64 // 0..1 of full scale (default 0.5)
	NoiseAmp     float64 // 0..1 of full scale, uniform (default 0.05)
	Seed         uint64  // PRNG seed (default 1)
	Realtime     bool    // sleep to pace blocks at the sample rate
	MaxBlocks    int     // stop after this many blocks (0 = unlimited)
}

// Device implements driver.Device with synthetic samples.
type Device struct {
	cfg  Config
	pool *driver.Pool

	mu      sync.Mutex
	center  int64
	rate    int
	retune  bool
	started bool
	cancel  context.CancelFunc
	done    chan struct{}

	lose     chan struct{}
	loseOnce sync.Once
	err      atomic.Pointer[error]
}

// New creates a fake device. Zero Config fields take defaults.
func New(cfg Config) *Device {
	if cfg.ID == "" {
		cfg.ID = "fake-0"
	}
	if cfg.Rate == 0 {
		cfg.Rate = 2048000
	}
	if cfg.BlockSamples == 0 {
		cfg.BlockSamples = 16384
	}
	if cfg.ToneAmp == 0 {
		cfg.ToneAmp = 0.5
	}
	if cfg.NoiseAmp == 0 {
		cfg.NoiseAmp = 0.05
	}
	if cfg.Seed == 0 {
		cfg.Seed = 1
	}
	return &Device{
		cfg:    cfg,
		pool:   driver.NewPool(cfg.BlockSamples * driver.FormatCU8.BytesPerSample()),
		center: 118000000,
		rate:   cfg.Rate,
		lose:   make(chan struct{}),
	}
}

// Pool exposes the block pool (for the dropped counter in tests).
func (d *Device) Pool() *driver.Pool { return d.pool }

func (d *Device) Info() driver.Info {
	return driver.Info{Driver: "fake", ID: d.cfg.ID, Serial: d.cfg.ID, Name: "Fake SDR", Tuner: "synthetic"}
}

func (d *Device) Capabilities() driver.Capabilities {
	return driver.Capabilities{
		SampleRates: []int{d.cfg.Rate},
		FreqMinHz:   24000000,
		FreqMaxHz:   1766000000,
		Formats:     []driver.Format{driver.FormatCU8},
		AutoGain:    true,
		PPM:         true,
	}
}

func (d *Device) SetCenter(hz int64) error {
	d.mu.Lock()
	d.center = hz
	d.retune = true
	d.mu.Unlock()
	return nil
}

func (d *Device) SetSampleRate(rate int) error {
	if rate != d.cfg.Rate {
		return driver.Unavailable("fake device supports a single sample rate")
	}
	return nil
}

func (d *Device) SetGain(driver.GainSpec) error { return nil }
func (d *Device) SetPPM(int) error              { return nil }
func (d *Device) SetBiasTee(bool) error         { return nil }

// Start launches the producer goroutine.
func (d *Device) Start(ctx context.Context, sink driver.Sink) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.started {
		return driver.ErrBusy
	}
	d.started = true
	ctx, d.cancel = context.WithCancel(ctx)
	d.done = make(chan struct{})
	go d.run(ctx, sink, d.done)
	return nil
}

// Lose ends the stream as if the unit had been unplugged: Done closes and
// Err matches driver.ErrLost (device-manager reconnection tests).
func (d *Device) Lose() { d.loseOnce.Do(func() { close(d.lose) }) }

// Err reports why the stream ended on its own (ErrLost after Lose), or nil.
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

// Close stops the producer and waits for it.
func (d *Device) Close() error {
	d.mu.Lock()
	cancel, done := d.cancel, d.done
	d.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	return nil
}

func (d *Device) run(ctx context.Context, sink driver.Sink, done chan struct{}) {
	defer close(done)
	state := d.cfg.Seed
	next := func() float64 { // xorshift64*, uniform in [-1,1)
		state ^= state >> 12
		state ^= state << 25
		state ^= state >> 27
		return float64((state*2685821657736338717)>>11)/float64(1<<52) - 1
	}
	var phase float64
	var seq uint64
	interval := time.Duration(float64(d.cfg.BlockSamples) / float64(d.cfg.Rate) * float64(time.Second))
	for n := 0; d.cfg.MaxBlocks == 0 || n < d.cfg.MaxBlocks; n++ {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-d.lose:
			err := driver.ErrLost
			d.err.Store(&err)
			return
		default:
		}
		d.mu.Lock()
		center, rate, retuned := d.center, d.rate, d.retune
		d.retune = false
		d.mu.Unlock()

		b := d.pool.Get()
		b.Format = driver.FormatCU8
		b.Seq = seq
		b.CaptureNs = time.Now().UnixNano()
		b.Center = center
		b.Rate = rate
		b.Retuned = retuned
		seq++

		step := 2 * math.Pi * d.cfg.ToneHz / float64(rate)
		for i := 0; i < d.cfg.BlockSamples; i++ {
			s, c := math.Sincos(phase)
			phase += step
			if phase > math.Pi {
				phase -= 2 * math.Pi
			}
			iv := d.cfg.ToneAmp*c + d.cfg.NoiseAmp*next()
			qv := d.cfg.ToneAmp*s + d.cfg.NoiseAmp*next()
			b.Samples[2*i] = toU8(iv)
			b.Samples[2*i+1] = toU8(qv)
		}
		sink.Push(b)

		if d.cfg.Realtime {
			select {
			case <-ctx.Done():
				return
			case <-d.lose:
			case <-time.After(interval):
			}
		}
	}
}

func toU8(v float64) byte {
	x := math.Round(127.5 + 127.5*v)
	if x < 0 {
		return 0
	}
	if x > 255 {
		return 255
	}
	return byte(x)
}
