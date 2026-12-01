package fft

// RealPlan transforms N real samples through one N/2-point complex FFT: the
// even samples are the real part and the odd samples the imaginary part of
// z, Z = FFT(z), and the spectrum of x is split back out of Z with
// E[k] = (Z[k] + Z*[N/2−k])/2, O[k] = −j(Z[k] − Z*[N/2−k])/2,
// X[k] = E[k] + e^(−2πik/N)·O[k] for k = 0..N/2.
type RealPlan struct {
	n    int
	half *Plan
	tw   []complex64 // e^(−2πik/N), k = 0..N/2
	work []complex64
}

// NewRealPlan returns a plan for n real samples (a power of two ≥ 2).
func NewRealPlan(n int) (*RealPlan, error) {
	if n < 2 {
		return nil, ErrSize
	}
	h, err := NewPlan(n / 2)
	if err != nil {
		return nil, err
	}
	r := &RealPlan{n: n, half: h, tw: make([]complex64, n/2+1), work: make([]complex64, n/2)}
	for k := range r.tw {
		r.tw[k] = twiddle(k, n, -1)
	}
	return r, nil
}

// Len returns N, the number of real samples.
func (r *RealPlan) Len() int { return r.n }

// Forward writes the N/2+1 non-negative-frequency bins of src (N reals) into dst.
func (r *RealPlan) Forward(dst []complex64, src []float32) {
	h := r.n / 2
	dst = dst[:h+1]
	src = src[:r.n]
	z := r.work
	for k := range z {
		z[k] = complex(src[2*k], src[2*k+1])
	}
	r.half.Forward(z, z)
	for k := 0; k <= h/2; k++ {
		zk, zm := z[k%h], z[(h-k)%h]
		e := (zk + conj(zm)) * 0.5
		o := (zk - conj(zm)) * 0.5
		o = complex(imag(o), -real(o)) // −j·o
		dst[k] = e + r.tw[k]*o
		// Mirror bin h−k from the same pair (Z[h−k], Z*[k]).
		if m := h - k; m != k {
			em := (zm + conj(zk)) * 0.5
			om := (zm - conj(zk)) * 0.5
			om = complex(imag(om), -real(om))
			dst[m] = em + r.tw[m]*om
		}
	}
}

// Inverse writes N real samples from the N/2+1 bins of src (unnormalised:
// Inverse(Forward(x)) = N·x). The imaginary parts of bins 0 and N/2 are ignored.
func (r *RealPlan) Inverse(dst []float32, src []complex64) {
	h := r.n / 2
	src = src[:h+1]
	dst = dst[:r.n]
	z := r.work
	for k := range h {
		xk, xm := src[k], conj(src[h-k])
		e := xk + xm
		o := (xk - xm) * conj(r.tw[k])
		z[k] = e + complex(-imag(o), real(o)) // e + j·o
	}
	r.half.Inverse(z, z)
	for k, v := range z {
		dst[2*k], dst[2*k+1] = real(v), imag(v)
	}
}

func conj(x complex64) complex64 { return complex(real(x), -imag(x)) }
