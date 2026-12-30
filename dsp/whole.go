package dsp

import (
	"math"
	"math/cmplx"
)

// Resample converts a whole signal from one rate to another, such as a
// recording that is already in memory. The result has len(in)·to/from samples
// (rounded down) and no delay: sample k is the input at time k/to. The ends
// are filtered as if there was silence beyond them. It works in one pass and
// allocates; a stream wants Rational.
//
// The ratio is exact when it is within the limits of Rational;
// otherwise it is the one of Arbitrary, within 2^-41 input samples per output.
func Resample(in []float32, from, to int, s ResamplerSpec) ([]float32, error) {
	if from < 1 || to < 1 {
		return nil, ErrInvalidParameter
	}
	if from == to {
		return append([]float32(nil), in...), nil
	}
	out := make([]float32, int(int64(len(in))*int64(to)/int64(from)))
	// An error of Rational is of its limits, or of the spec, which Arbitrary then refuses too.
	if r, err := NewRational(to, from, s); err == nil {
		late := int(math.Round(r.delay * float64(r.l))) // exact: the prototype is odd
		r.pos, r.p = late/r.l, late%r.l
		n, _ := r.ProcessReal(out, in)
		r.ProcessReal(out[n:], make([]float32, r.width+r.m/r.l+1))
		return out, nil
	}
	a, err := NewArbitrary(float64(to)/float64(from), s)
	if err != nil {
		return nil, err
	}
	a.pos = int64(math.Round(a.delay * float64(fracOne)))
	x, y := make([]complex64, piece), make([]complex64, a.OutputsFor(piece)+int(math.Ceil(piece*a.ratio))+1)
	for at, n := 0, 0; n < len(out); at += piece {
		clear(x)
		for i := at; i < min(at+piece, len(in)); i++ {
			x[i-at] = complex(in[i], 0)
		}
		k, _ := a.Process(y, x)
		for _, v := range y[:min(k, len(out)-n)] {
			out[n] = real(v)
			n++
		}
	}
	return out, nil
}

// Shift moves a whole block of complex128 samples by a frequency given in
// cycles per sample, starting at phase 0, in place. It is the NCO for work in
// double precision on blocks; a stream wants NCO.
func Shift(x []complex128, cycles float64) {
	const every = 64 // samples between exact phases, so that rounding does not grow
	turn := cmplx.Rect(1, 2*math.Pi*cycles)
	var now complex128
	for i := range x {
		if i%every == 0 {
			now = cmplx.Rect(1, 2*math.Pi*cycles*float64(i))
		}
		x[i] *= now
		now *= turn
	}
}
