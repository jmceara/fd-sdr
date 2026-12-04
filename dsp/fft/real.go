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
// The split runs on float32 parts: Go computes a complex64 product in
// float64, several times slower on a small ARM core.
func (r *RealPlan) Forward(dst []complex64, src []float32) {
	h := r.n / 2
	dst = dst[:h+1]
	src = src[:r.n]
	z := r.work
	for k := range z {
		z[k] = complex(src[2*k], src[2*k+1])
	}
	r.half.Forward(z, z)
	tw := r.tw[:h+1]
	for k := 0; k <= h/2; k++ {
		m := h - k
		zk, zm := z[k], z[0] // Z[N/2] is Z[0]
		if k > 0 {
			zm = z[m]
		}
		ar, ai, br, bi := real(zk), imag(zk), real(zm), imag(zm)
		// E = (Z[k] + Z*[m])/2, O = (Z[k] − Z*[m])/2, X[k] = E + W^k·(−j·O).
		er, ei := 0.5*(ar+br), 0.5*(ai-bi)
		or, oi := 0.5*(ar-br), 0.5*(ai+bi)
		c, s := real(tw[k]), imag(tw[k])
		dst[k] = complex(er+c*oi+s*or, ei+s*oi-c*or)
		// Mirror bin m from the same pair: E' = conj(E), O' = −conj(O).
		if m != k {
			c, s := real(tw[m]), imag(tw[m])
			dst[m] = complex(er+c*oi-s*or, -ei+s*oi+c*or)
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
	tw := r.tw[:h]
	for k := range z {
		// e = X[k] + X*[h−k], o = (X[k] − X*[h−k])·conj(W^k), Z[k] = e + j·o.
		a, b := real(src[k]), imag(src[k])
		c, d := real(src[h-k]), imag(src[h-k])
		t, s := real(tw[k]), imag(tw[k])
		pr, pi := a-c, b+d
		or, oi := pr*t+pi*s, pi*t-pr*s
		z[k] = complex(a+c-oi, b-d+or)
	}
	r.half.Inverse(z, z)
	for k, v := range z {
		dst[2*k], dst[2*k+1] = real(v), imag(v)
	}
}

func conj(x complex64) complex64 { return complex(real(x), -imag(x)) }
