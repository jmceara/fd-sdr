package iqfile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"git.jonis.com.br/jmaurin/fd-sdr/driver"
	"git.jonis.com.br/jmaurin/fd-sdr/internal/backoff"
)

const defaultBlockSamples = 16384

// Options configures Open.
type Options struct {
	Path string // sample file (.cu8/.cs16/.cf32)
	// Realtime paces blocks at the recorded sample rate (a live-like source);
	// false replays as fast as the sink takes them (benchmarks, CI).
	Realtime bool
	// Loop restarts at the beginning at the end of the file instead of ending.
	Loop         bool
	BlockSamples int // complex samples per block (default 16384)
	// Sidecar replaces the .json file (a raw capture without one); its Format
	// may be empty, then the extension decides.
	Sidecar *Sidecar

	clock backoff.Clock // tests: virtual time
}

// Device replays one recording. It implements driver.Device; the centre and
// rate are those of the recording.
type Device struct {
	opts   Options
	side   Sidecar
	format driver.Format
	f      *os.File
	pool   *driver.Pool

	mu      sync.Mutex
	started bool
	closed  bool
	cancel  context.CancelFunc
	done    chan struct{}
	err     atomic.Pointer[error]
	passes  atomic.Uint64
}

var _ driver.Device = (*Device)(nil)

// Open reads the sidecar (or Options.Sidecar) and opens the sample file.
func Open(o Options) (*Device, error) {
	var side Sidecar
	if o.Sidecar != nil {
		side = *o.Sidecar
		if side.Format == "" {
			f, err := FormatOf(o.Path)
			if err != nil {
				return nil, err
			}
			side.Format = f.String()
		}
		if err := side.Validate(); err != nil {
			return nil, err
		}
	} else {
		var err error
		if side, err = ReadSidecar(SidecarPath(o.Path)); err != nil {
			return nil, err
		}
	}
	format, _ := ParseFormat(side.Format)
	if ext, err := FormatOf(o.Path); err == nil && ext != format {
		return nil, fmt.Errorf("iqfile: %s holds %s but the sidecar says %s", o.Path, ext, format)
	}
	if o.BlockSamples == 0 {
		o.BlockSamples = defaultBlockSamples
	}
	if o.BlockSamples < 1 {
		return nil, fmt.Errorf("iqfile: block of %d samples", o.BlockSamples)
	}
	if o.clock == nil {
		o.clock = backoff.Real{}
	}
	f, err := os.Open(o.Path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrNotFound, err)
	}
	return &Device{opts: o, side: side, format: format, f: f,
		pool: driver.NewPool(o.BlockSamples * format.BytesPerSample())}, nil
}

// Sidecar returns the recording's description.
func (d *Device) Sidecar() Sidecar { return d.side }

// Pool exposes the block pool.
func (d *Device) Pool() *driver.Pool { return d.pool }

// Passes is how many times the whole file was replayed (Loop).
func (d *Device) Passes() uint64 { return d.passes.Load() }

// Info names the device after the file.
func (d *Device) Info() driver.Info {
	base := filepath.Base(d.opts.Path)
	return driver.Info{Driver: "iqfile", ID: "iqfile-" + strings.TrimSuffix(base, filepath.Ext(base)),
		Serial: d.opts.Path, Name: "IQ file " + base, Tuner: "recording"}
}

// Capabilities: one rate, one centre, the file's format.
func (d *Device) Capabilities() driver.Capabilities {
	return driver.Capabilities{
		SampleRates: []int{d.side.Rate},
		FreqMinHz:   d.side.CenterHz,
		FreqMaxHz:   d.side.CenterHz,
		Formats:     []driver.Format{d.format},
	}
}

// SetCenter accepts only the recorded centre.
func (d *Device) SetCenter(hz int64) error {
	if hz != d.side.CenterHz {
		return fmt.Errorf("iqfile: the recording is fixed at %d Hz (asked %d)", d.side.CenterHz, hz)
	}
	return nil
}

// SetSampleRate accepts only the recorded rate.
func (d *Device) SetSampleRate(rate int) error {
	if rate != d.side.Rate {
		return fmt.Errorf("iqfile: the recording is fixed at %d S/s (asked %d)", d.side.Rate, rate)
	}
	return nil
}

// SetGain is accepted and ignored: the gain is baked into the recording.
func (d *Device) SetGain(driver.GainSpec) error { return nil }

// SetPPM is accepted and ignored.
func (d *Device) SetPPM(int) error { return nil }

// SetBiasTee: a file has no antenna feed; only "off" is accepted.
func (d *Device) SetBiasTee(on bool) error {
	if on {
		return driver.Unavailable("an IQ file has no antenna feed")
	}
	return nil
}

// Start launches the replay goroutine.
func (d *Device) Start(ctx context.Context, sink driver.Sink) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("iqfile: device closed")
	}
	if d.started {
		return driver.ErrBusy
	}
	d.started = true
	ctx, d.cancel = context.WithCancel(ctx)
	d.done = make(chan struct{})
	go d.run(ctx, sink, d.done)
	return nil
}

// Err reports a read failure (matches driver.ErrLost); nil after a normal end of file.
func (d *Device) Err() error {
	if p := d.err.Load(); p != nil {
		return *p
	}
	return nil
}

// Done is closed when the replay has ended (end of file without Loop, Close,
// cancel or error); nil before Start.
func (d *Device) Done() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.done
}

// Close stops the replay, waits for it and closes the file.
func (d *Device) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	cancel, done := d.cancel, d.done
	d.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	return d.f.Close()
}

func (d *Device) fail(err error) { d.err.CompareAndSwap(nil, &err) }

func (d *Device) run(ctx context.Context, sink driver.Sink, done chan struct{}) {
	defer close(done)
	bps := d.format.BytesPerSample()
	rate := int64(d.side.Rate)
	clk := d.opts.clock
	start := clk.Now()
	var sent int64 // complex samples handed out since Start
	var seq uint64
	passBytes := 0
	for ctx.Err() == nil {
		b := d.pool.Get()
		n, err := io.ReadFull(d.f, b.Samples)
		n -= n % bps
		if n > 0 {
			if d.opts.Realtime {
				due := start.Add(time.Duration(sent * int64(time.Second) / rate))
				if w := due.Sub(clk.Now()); w > 0 {
					if clk.Sleep(ctx, w) != nil {
						b.Release()
						return
					}
				}
			}
			b.Samples = b.Samples[:n]
			b.Format = d.format
			b.Seq = seq
			b.CaptureNs = start.UnixNano() + sent*int64(time.Second)/rate
			b.Center = d.side.CenterHz
			b.Rate = d.side.Rate
			seq++
			sent += int64(n / bps)
			passBytes += n
			sink.Push(b)
		} else {
			b.Release()
		}
		switch {
		case err == nil:
			continue
		case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
			d.passes.Add(1)
			if !d.opts.Loop {
				return
			}
			if passBytes == 0 {
				d.fail(fmt.Errorf("%w: iqfile: %s holds no whole sample", driver.ErrLost, d.opts.Path))
				return
			}
			passBytes = 0
			if _, serr := d.f.Seek(0, io.SeekStart); serr != nil {
				d.fail(fmt.Errorf("%w: iqfile: %v", driver.ErrLost, serr))
				return
			}
		default:
			d.fail(fmt.Errorf("%w: iqfile: %v", driver.ErrLost, err))
			return
		}
	}
}
