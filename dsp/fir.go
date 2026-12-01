// Ported from SatWebReceiver crates/swr-dsp/src/filter/mod.rs (relicensed under Apache-2.0 by its author).

package dsp

import "git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"

// piece is the number of input samples loaded into a delay line at a time.
const piece = 1024

// DotRC returns Σ taps[k]·x[k] for real taps and complex samples (len(x) ≥
// len(taps)): the FIR inner product, run by the vector kernel simd.DotRC
// (generic reference: simd.DotRCGeneric).
func DotRC(taps []float32, x []complex64) complex64 { return simd.DotRC(taps, x) }

// delayLine holds the last width−1 samples followed by a piece of input,
// contiguous: the window ending at piece sample j is buf[j : j+width].
type delayLine struct {
	buf   []complex64
	width int
}

func newDelayLine(width int) delayLine {
	return delayLine{buf: make([]complex64, width-1+piece), width: width}
}

// load copies p (len ≤ piece) after the history and returns the slice that
// holds history + p.
func (d *delayLine) load(p []complex64) []complex64 {
	h := d.width - 1
	copy(d.buf[h:], p)
	return d.buf[:h+len(p)]
}

// shift keeps the last width−1 samples of a loaded piece of length n as the
// new history.
func (d *delayLine) shift(n int) {
	h := d.width - 1
	copy(d.buf[:h], d.buf[n:n+h])
}

func (d *delayLine) reset() { clear(d.buf) }

// reverseTaps returns the taps in reverse order, so that y[n] = Σ rev[k]·w[k]
// over the oldest-first window w.
func reverseTaps(taps []float32) []float32 {
	r := make([]float32, len(taps))
	for i, t := range taps {
		r[len(taps)-1-i] = t
	}
	return r
}

// FIR is a streaming FIR filter with real taps on complex samples; the history
// carries over from one call to the next.
type FIR struct {
	rev  []float32
	line delayLine
}

// NewFIR returns a filter with the given taps (1..MaxTaps).
func NewFIR(taps []float32) (*FIR, error) {
	if len(taps) == 0 || len(taps) > MaxTaps {
		return nil, ErrInvalidParameter
	}
	return &FIR{rev: reverseTaps(taps), line: newDelayLine(len(taps))}, nil
}

// Taps returns the number of taps.
func (f *FIR) Taps() int { return len(f.rev) }

// Reset clears the history.
func (f *FIR) Reset() { f.line.reset() }

// Process filters src into dst (one output per input; dst must not alias src)
// and returns min(len(dst), len(src)).
func (f *FIR) Process(dst, src []complex64) int {
	n := min(len(dst), len(src))
	w := len(f.rev)
	for off := 0; off < n; off += piece {
		p := src[off:min(off+piece, n)]
		buf := f.line.load(p)
		out := dst[off : off+len(p)]
		for j := range out {
			out[j] = DotRC(f.rev, buf[j:j+w])
		}
		f.line.shift(len(p))
	}
	return n
}

// FIRDecimator filters and keeps one output in every M, computing only the
// kept outputs (N/M multiply-adds per input sample). Its outputs equal every
// M-th output of the full-rate FIR, starting with the first.
type FIRDecimator struct {
	rev   []float32
	line  delayLine
	decim int
	phase int // inputs before the next output, 0..decim−1
}

// NewFIRDecimator returns a decimating filter by decim ≥ 1.
func NewFIRDecimator(taps []float32, decim int) (*FIRDecimator, error) {
	if len(taps) == 0 || len(taps) > MaxTaps || decim < 1 {
		return nil, ErrInvalidParameter
	}
	return &FIRDecimator{rev: reverseTaps(taps), line: newDelayLine(len(taps)), decim: decim}, nil
}

// Decimation returns M.
func (f *FIRDecimator) Decimation() int { return f.decim }

// OutputsFor returns the exact number of outputs n more inputs produce.
func (f *FIRDecimator) OutputsFor(n int) int {
	if n <= f.phase {
		return 0
	}
	return (n - f.phase + f.decim - 1) / f.decim
}

// Reset clears the history and the phase.
func (f *FIRDecimator) Reset() { f.line.reset(); f.phase = 0 }

// Process filters src into dst and returns the outputs written and the inputs
// consumed. When dst is too short for every output, only the inputs whose
// outputs fit are consumed.
func (f *FIRDecimator) Process(dst, src []complex64) (nOut, nIn int) {
	nIn = len(src)
	if f.OutputsFor(nIn) > len(dst) {
		if len(dst) == 0 {
			nIn = f.phase
		} else {
			nIn = f.phase + (len(dst)-1)*f.decim + 1
		}
	}
	w := len(f.rev)
	j := f.phase
	for off := 0; off < nIn; off += piece {
		p := src[off:min(off+piece, nIn)]
		buf := f.line.load(p)
		for ; j < len(p); j += f.decim {
			dst[nOut] = DotRC(f.rev, buf[j:j+w])
			nOut++
		}
		j -= len(p)
		f.line.shift(len(p))
	}
	f.phase = j
	return nOut, nIn
}
