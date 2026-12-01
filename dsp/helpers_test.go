package dsp

import (
	"math"
	"math/cmplx"
	"math/rand/v2"
)

// tone returns n samples of amp·e^(j2π·f·k) (f in cycles/sample).
func tone(n int, f, amp float64) []complex64 {
	x := make([]complex64, n)
	for k := range x {
		s, c := math.Sincos(2 * math.Pi * f * float64(k))
		x[k] = complex(float32(amp*c), float32(amp*s))
	}
	return x
}

// toneAmp returns |Σ y[k]·e^(−j2π·f·k)|/N: the amplitude of the component of y at f.
func toneAmp(y []complex64, f float64) float64 {
	var acc complex128
	for k, v := range y {
		s, c := math.Sincos(-2 * math.Pi * f * float64(k))
		acc += complex128(v) * complex(c, s)
	}
	return cmplx.Abs(acc) / float64(len(y))
}

func db(x float64) float64 { return 20 * math.Log10(max(x, 1e-20)) }

func noise(n int, seed uint64) []complex64 {
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	x := make([]complex64, n)
	for i := range x {
		x[i] = complex(float32(r.NormFloat64()*0.3), float32(r.NormFloat64()*0.3))
	}
	return x
}

func maxAbsDiff(a, b []complex64) float64 {
	var m float64
	for i := range a {
		m = max(m, cmplx.Abs(complex128(a[i]-b[i])))
	}
	return m
}
