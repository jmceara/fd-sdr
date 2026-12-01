// Ported from SatWebReceiver crates/swr-dsp/src/fft/mod.rs (relicensed under Apache-2.0 by its author).

// Package spectrum computes the spectrum frames of the airband UI: windowed
// FFT of the most recent Size samples at frame instants Stride samples apart,
// power P = |X|²/(Σw)² in dBFS (floor −200), FFT-shifted (index N/2 = 0 Hz),
// linear averaging (block/exponential), median noise floor, 8-bit
// quantisation and max-reduction to the width a client asked for.
//
// Normalisation: a complex tone of amplitude A centred on a bin reads
// 20·log10(A) dBFS with every window; white noise of power σ² reads σ²·ENBW/N
// per bin. The spectrum is a lease: the engine computes only while a client
// watches; when the channelizer already ran a rectangular-window FFT of the
// same size, PowerFromBins turns its bins into a frame without another FFT.
package spectrum

import (
	"errors"
	"math"
	"math/bits"

	"git.jonis.com.br/jmaurin/fd-sdr/dsp"
	"git.jonis.com.br/jmaurin/fd-sdr/dsp/fft"
	"git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"
)

const (
	// MinSize is the smallest FFT size.
	MinSize = 16
	// MaxSize is the largest FFT size.
	MaxSize = 65536
	// MaxOverlap is the largest fraction of a frame shared with the previous one.
	MaxOverlap = 0.9
	// DBFSFloor is the lowest reported level (no −Inf).
	DBFSFloor  = -200.0
	powerFloor = 1e-20 // 10^(DBFSFloor/10)
)

// ErrConfig is returned for a configuration outside its ranges.
var ErrConfig = errors.New("spectrum: invalid configuration")

// Config configures an Engine.
type Config struct {
	Size       int        // power of two, MinSize..MaxSize
	Window     dsp.Window // analysis window
	Overlap    float64    // 0..MaxOverlap; bounds the frame rate at high fps
	SampleRate int        // input samples/s, > 0
	FPS        int        // requested frames per second, > 0
}

// Validate checks the configuration.
func (c Config) Validate() error {
	if c.Size < MinSize || c.Size > MaxSize || bits.OnesCount(uint(c.Size)) != 1 ||
		!(c.Overlap >= 0 && c.Overlap <= MaxOverlap) || c.SampleRate <= 0 || c.FPS <= 0 {
		return ErrConfig
	}
	return nil
}

// Stride returns the samples between frame instants: the larger of
// ⌈SampleRate/FPS⌉ and the shortest hop the overlap allows.
func (c Config) Stride() int {
	interval := (c.SampleRate + c.FPS - 1) / c.FPS
	shared := int(math.Floor(float64(c.Size) * c.Overlap))
	hop := c.Size - min(shared, c.Size-1)
	return max(interval, hop)
}

// Frame is one spectrum, valid only during the callback that receives it.
type Frame struct {
	Seq        uint64    // number since configuration or Reset, from 0
	EndSample  uint64    // index of the sample after the frame's last one
	SampleRate int       // input rate
	Power      []float32 // linear power per bin (full-scale tone = 1), DC-centred
	DBFS       []float32 // the same in dBFS, floored at DBFSFloor
}

// BinWidth returns the width of one bin in Hz.
func (f *Frame) BinWidth() float64 { return float64(f.SampleRate) / float64(len(f.Power)) }

// OffsetHz returns the offset from the centre frequency of output index i.
func (f *Frame) OffsetHz(i int) float64 { return float64(i-len(f.Power)/2) * f.BinWidth() }

// Engine turns a sample stream into frames. One engine per spectrum tap; it
// is not safe for concurrent use. Process allocates nothing.
type Engine struct {
	cfg       Config
	stride    int
	plan      *fft.Plan
	window    []float32
	scale     float32
	history   []complex64 // circular, oldest at pos once full
	pos       int
	filled    int
	countdown int
	work      []complex64
	power     []float32
	dbfs      []float32
	samples   uint64
	seq       uint64
	frame     Frame // handed to the callback; reused so Process does not allocate
}

// NewEngine builds an engine: plan, window and buffers.
func NewEngine(cfg Config) (*Engine, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	p, err := fft.NewPlan(cfg.Size)
	if err != nil {
		return nil, err
	}
	e := &Engine{cfg: cfg, stride: cfg.Stride(), plan: p, window: cfg.Window.Coefficients(cfg.Size),
		history: make([]complex64, cfg.Size), work: make([]complex64, cfg.Size),
		power: make([]float32, cfg.Size), dbfs: make([]float32, cfg.Size)}
	var sum float64
	for _, w := range e.window {
		sum += float64(w)
	}
	e.scale = float32(1 / (sum * sum))
	e.Reset()
	return e, nil
}

// Config returns the configuration.
func (e *Engine) Config() Config { return e.cfg }

// Stride returns the samples between frames.
func (e *Engine) Stride() int { return e.stride }

// Reset forgets the history and restarts the counters.
func (e *Engine) Reset() {
	e.pos, e.filled, e.countdown, e.samples, e.seq = 0, 0, e.cfg.Size, 0, 0
}

// Process feeds samples; fn receives every frame whose instant falls in this
// input, in order. It returns the number of frames produced.
func (e *Engine) Process(in []complex64, fn func(*Frame)) int {
	produced := 0
	size := e.cfg.Size
	for len(in) > 0 {
		take := min(len(in), e.countdown)
		now := in[:take]
		in = in[take:]
		// Samples more than Size before the next frame instant never enter a frame.
		skip := min(take, max(e.countdown-size, 0))
		e.push(now[skip:])
		e.countdown -= take
		e.samples += uint64(take)
		if e.countdown == 0 {
			e.countdown = e.stride
			if e.filled == size {
				e.compute()
				e.frame = Frame{Seq: e.seq, EndSample: e.samples, SampleRate: e.cfg.SampleRate,
					Power: e.power, DBFS: e.dbfs}
				fn(&e.frame)
				e.seq++
				produced++
			}
		}
	}
	return produced
}

func (e *Engine) push(c []complex64) {
	size := e.cfg.Size
	if len(c) >= size {
		copy(e.history, c[len(c)-size:])
		e.pos, e.filled = 0, size
		return
	}
	first := min(len(c), size-e.pos)
	copy(e.history[e.pos:], c[:first])
	copy(e.history, c[first:])
	e.pos = (e.pos + len(c)) % size
	e.filled = min(e.filled+len(c), size)
}

func (e *Engine) compute() {
	older, newer := e.history[e.pos:], e.history[:e.pos]
	w := e.window
	for i, x := range older {
		e.work[i] = complex(real(x)*w[i], imag(x)*w[i])
	}
	off := len(older)
	for i, x := range newer {
		e.work[off+i] = complex(real(x)*w[off+i], imag(x)*w[off+i])
	}
	e.plan.Forward(e.work, e.work)
	PowerFromBins(e.power, e.work, e.scale)
	ToDBFS(e.dbfs, e.power)
}

// PowerFromBins writes |X|²·scale of FFT bins into power, FFT-shifted
// (power[i] = bin (i + N/2) mod N). scale is 1/(Σw)² of the window used.
func PowerFromBins(power []float32, bins []complex64, scale float32) {
	n := len(bins)
	h := n / 2
	power = power[:n]
	simd.Power(power[:n-h], bins[h:], scale)
	simd.Power(power[n-h:], bins[:h], scale)
}

// ToDBFS converts linear power to dBFS, floored at DBFSFloor.
func ToDBFS(dbfs, power []float32) {
	n := min(len(dbfs), len(power))
	for i, p := range power[:n] {
		dbfs[i] = float32(10 * math.Log10(float64(max(p, powerFloor))))
	}
}
