package fft

import (
	"math"
	"math/bits"
	"math/cmplx"
	"sync"
)

// Double transforms complex128 vectors of any size whose only prime factors
// are 2, 3 and 5. It is for work on whole blocks of a narrow signal, such as a
// long period of audio, where the exact length or the last digits matter; a
// Plan is several times faster and is the one for the spectrum of a receiver.
//
// It is a recursive decimation in time with radix 4, 2, 3 and 5 butterflies
// (J. W. Cooley, J. W. Tukey, Math. Comp. 19, 1965). A Double keeps no state:
// goroutines may share one. Transforms are unnormalised, as those of Plan.
type Double struct {
	n        int
	factors  []int
	fwd, inv func() []complex128 // e^(∓2πi·k/N), each made at its first use
}

var doubles sync.Map // int → *Double

// NewDouble returns the transform of size n, shared by all who ask for it.
func NewDouble(n int) (*Double, error) {
	if d, ok := doubles.Load(n); ok {
		return d.(*Double), nil
	}
	if n < 1 {
		return nil, ErrDoubleSize
	}
	d := &Double{n: n}
	rest := n
	for _, p := range []int{5, 3} {
		for ; rest%p == 0; rest /= p {
			d.factors = append(d.factors, p)
		}
	}
	if bits.OnesCount(uint(rest)) != 1 {
		return nil, ErrDoubleSize
	}
	if bits.TrailingZeros(uint(rest))%2 == 1 {
		d.factors = append(d.factors, 2)
		rest /= 2
	}
	for ; rest > 1; rest /= 4 {
		d.factors = append(d.factors, 4)
	}
	turns := func(sign float64) func() []complex128 {
		return sync.OnceValue(func() []complex128 {
			t := make([]complex128, n)
			for k := range t {
				t[k] = cmplx.Rect(1, sign*2*math.Pi*float64(k)/float64(n))
			}
			return t
		})
	}
	d.fwd, d.inv = turns(-1), turns(+1)
	v, _ := doubles.LoadOrStore(n, d)
	return v.(*Double), nil
}

// Len returns the transform size.
func (d *Double) Len() int { return d.n }

// Forward writes X[k] = Σ x[j]·e^(−2πi·jk/N) of src into dst. Both must have
// length ≥ N and must not overlap.
func (d *Double) Forward(dst, src []complex128) {
	r := doubleRun{turns: d.fwd(), quarter: -1}
	r.pass(dst[:d.n], src[:d.n], 1, d.factors)
}

// Inverse writes x[j] = Σ X[k]·e^(+2πi·jk/N) (unnormalised) of src into dst,
// under the same conditions as Forward.
func (d *Double) Inverse(dst, src []complex128) {
	r := doubleRun{turns: d.inv(), quarter: +1}
	r.pass(dst[:d.n], src[:d.n], 1, d.factors)
}

// doubleRun is one direction; quarter is the sign of its quarter of a turn.
type doubleRun struct {
	turns   []complex128
	quarter float64
}

func (r *doubleRun) pass(dst, src []complex128, stride int, factors []int) {
	if len(factors) == 0 {
		dst[0] = src[0]
		return
	}
	p := factors[0]
	m := len(dst) / p
	if m == 1 && p == 4 { // the innermost ones, without twiddles
		dst[0], dst[1], dst[2], dst[3] = r.four(src[0], src[stride], src[2*stride], src[3*stride])
		return
	}
	for k := range p {
		r.pass(dst[k*m:(k+1)*m], src[k*stride:], stride*p, factors[1:])
	}
	switch p {
	case 2:
		x, y := dst[:m], dst[m:2*m]
		for j := range x {
			a, b := x[j], y[j]*r.turns[j*stride]
			x[j], y[j] = a+b, a-b
		}
	case 4:
		x0, x1, x2, x3 := dst[:m], dst[m:2*m], dst[2*m:3*m], dst[3*m:4*m]
		for j := range x0 {
			b, c, d := x1[j]*r.turns[j*stride], x2[j]*r.turns[2*j*stride], x3[j]*r.turns[3*j*stride]
			x0[j], x1[j], x2[j], x3[j] = r.four(x0[j], b, c, d)
		}
	default:
		r.odd(dst, p, m, stride)
	}
}

// odd is the butterfly of radix 3 and 5, by the definition.
func (r *doubleRun) odd(dst []complex128, p, m, stride int) {
	var x, turn [5]complex128
	for q := range p {
		turn[q] = r.turns[q*(len(r.turns)/p)]
	}
	for j := range m {
		for k := range p {
			x[k] = dst[j+k*m] * r.turns[k*j*stride]
		}
		for q := range p {
			sum, at := x[0], 0
			for k := 1; k < p; k++ {
				if at += q; at >= p {
					at -= p
				}
				sum += x[k] * turn[at]
			}
			dst[j+q*m] = sum
		}
	}
}

func (r *doubleRun) four(a, b, c, d complex128) (complex128, complex128, complex128, complex128) {
	s, t, u, v := a+c, a-c, b+d, b-d
	v = complex(-imag(v)*r.quarter, real(v)*r.quarter)
	return s + u, t + v, s - u, t - v
}
