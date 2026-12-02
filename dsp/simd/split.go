package simd

// Split layout: the passes in this file keep the vector, between the first
// and the last pass of a transform, with every four complex values stored as
// four real parts followed by four imaginary parts (eight float32, the size
// of four complex64). A vector kernel then loads and stores whole registers
// instead of de-interleaving and re-interleaving on every pass. A slice in
// the split layout is still a []complex64 with a length that is a multiple of
// 4, but its elements are meaningless one by one: GetSplit and SetSplit read
// and write value i. Sub-slices must start at a multiple of 4.
//
// The first pass reads the ordinary (interleaved) layout and writes the split
// one; the last pass does the opposite. Each pass has a pure Go twin; the
// kernels exist on arm64 (SplitNative).

// SplitNative reports whether this build has vector kernels for the split
// layout passes (arm64). The FFT plans them only then: elsewhere the vector
// radix-4 passes on interleaved data are faster than these in pure Go. It is a
// property of the build, not of SetImpl.
func SplitNative() bool { return splitNative }

// splitFloat returns float f of x seen as a []float32.
func splitFloat(x []complex64, f int) float32 {
	if f&1 == 0 {
		return real(x[f>>1])
	}
	return imag(x[f>>1])
}

func setSplitFloat(x []complex64, f int, v float32) {
	c := x[f>>1]
	if f&1 == 0 {
		x[f>>1] = complex(v, imag(c))
	} else {
		x[f>>1] = complex(real(c), v)
	}
}

// GetSplit returns value i of a slice in the split layout.
func GetSplit(x []complex64, i int) complex64 {
	f := 2*(i&^3) + i&3
	return complex(splitFloat(x, f), splitFloat(x, f+4))
}

// SetSplit writes value i of a slice in the split layout.
func SetSplit(x []complex64, i int, v complex64) {
	f := 2*(i&^3) + i&3
	setSplitFloat(x, f, real(v))
	setSplitFloat(x, f+4, imag(v))
}

// Radix4FirstPassSplit is Radix4FirstPass writing the split layout: for
// p < m = len(a) (a multiple of 4), with apc=a+c, amc=a−c, bpd=b+d, jb=j(b−d)
// taken at p, value 4p+k of y is
//
//	k=0: apc+bpd   k=1: w1·(amc−jb)   k=2: w2·(apc−bpd)   k=3: w3·(amc+jb)
//
// a, b, c, d are interleaved. tw holds the 3·m twiddles in the split layout
// too, w_k of butterfly p being value 12·(p/4) + 4·(k−1) + p%4: the twiddles
// of four butterflies are consecutive registers. y has length ≥ 4·m and does
// not overlap the inputs.
func Radix4FirstPassSplit(y, a, b, c, d, tw []complex64) { radix4FirstPassSplit(y, a, b, c, d, tw) }

// Radix4PassSplit is Radix4Pass with a, b, c, d and y in the split layout
// (s a multiple of 4; tw interleaved, three per group).
func Radix4PassSplit(y, a, b, c, d []complex64, s int, tw []complex64) {
	radix4PassSplit(y, a, b, c, d, s, tw)
}

// Radix4LastPassSplit is the last pass of a transform: one group of
// s = len(a) butterflies (a multiple of 4) whose twiddles are all 1, so
// nothing is multiplied. a, b, c, d are in the split layout, y is interleaved:
//
//	y[q] = apc+bpd   y[s+q] = amc−jb   y[2s+q] = apc−bpd   y[3s+q] = amc+jb
func Radix4LastPassSplit(y, a, b, c, d []complex64) { radix4LastPassSplit(y, a, b, c, d) }

// Radix8PassSplit runs one radix-8 Stockham pass of stride s (a multiple of
// 4) on the split layout: the work of a radix-4 and a radix-2 pass in one
// sweep of the vector. Part k of the input starts at x[k·step] and is m·s
// long, m = len(tw)/7 groups (step ≥ m·s and a multiple of 4: the parts may
// be spaced apart, which keeps eight streams a power of two apart out of the
// same cache sets). For p < m, q < s, with X[k] the 8-point forward DFT of
// the eight parts at s·p+q, value s(8p+k)+q of y is X[0] for k = 0 and
// tw[7p+k−1]·X[k] for k = 1..7.
//
// The inverse (inv) reads part 8−k where the forward pass reads part k, and
// takes conjugate twiddles. y has length ≥ 8·m·s and does not overlap x.
func Radix8PassSplit(y, x []complex64, step, s int, tw []complex64, inv bool) {
	radix8PassSplit(y, x, step, s, tw, inv)
}

// Radix8LastPassSplit is the last pass of a transform: one group of
// s = len(y)/8 butterflies (a multiple of 4) whose twiddles are all 1, so
// nothing is multiplied. x is in the split layout, part k at x[k·step]
// (step ≥ s); y is interleaved: y[k·s+q] = X[k].
func Radix8LastPassSplit(y, x []complex64, step int, inv bool) {
	radix8LastPassSplit(y, x, step, inv)
}

// Radix4FirstPassSplitGeneric is the pure Go reference of Radix4FirstPassSplit.
func Radix4FirstPassSplitGeneric(y, a, b, c, d, tw []complex64) {
	m := len(a)
	b, c, d = b[:m], c[:m], d[:m]
	for p := range m {
		t := 12*(p>>2) + p&3
		apc, amc := a[p]+c[p], a[p]-c[p]
		bpd, bmd := b[p]+d[p], b[p]-d[p]
		jb := complex(-imag(bmd), real(bmd))
		SetSplit(y, 4*p, apc+bpd)
		SetSplit(y, 4*p+1, GetSplit(tw, t)*(amc-jb))
		SetSplit(y, 4*p+2, GetSplit(tw, t+4)*(apc-bpd))
		SetSplit(y, 4*p+3, GetSplit(tw, t+8)*(amc+jb))
	}
}

// Radix4PassSplitGeneric is the pure Go reference of Radix4PassSplit.
func Radix4PassSplitGeneric(y, a, b, c, d []complex64, s int, tw []complex64) {
	m := len(a) / s
	for p := range m {
		w1, w2, w3 := tw[3*p], tw[3*p+1], tw[3*p+2]
		for q := range s {
			i := s*p + q
			va, vb, vc, vd := GetSplit(a, i), GetSplit(b, i), GetSplit(c, i), GetSplit(d, i)
			apc, amc := va+vc, va-vc
			bpd, bmd := vb+vd, vb-vd
			jb := complex(-imag(bmd), real(bmd))
			o := 4*s*p + q
			SetSplit(y, o, apc+bpd)
			SetSplit(y, o+s, w1*(amc-jb))
			SetSplit(y, o+2*s, w2*(apc-bpd))
			SetSplit(y, o+3*s, w3*(amc+jb))
		}
	}
}

// Radix4LastPassSplitGeneric is the pure Go reference of Radix4LastPassSplit.
func Radix4LastPassSplitGeneric(y, a, b, c, d []complex64) {
	s := len(a)
	y = y[:4*s]
	for q := range s {
		va, vb, vc, vd := GetSplit(a, q), GetSplit(b, q), GetSplit(c, q), GetSplit(d, q)
		apc, amc := va+vc, va-vc
		bpd, bmd := vb+vd, vb-vd
		jb := complex(-imag(bmd), real(bmd))
		y[q] = apc + bpd
		y[s+q] = amc - jb
		y[2*s+q] = apc - bpd
		y[3*s+q] = amc + jb
	}
}

// invSqrt2 is 1/√2 in float32 (0x3F3504F3), the rotation of the 8-point DFT.
const invSqrt2 = float32(0.70710678118654752440)

// dft8 is the 8-point forward DFT X[k] = Σ x[j]·e^(−2πi·jk/8) (Cooley-Tukey
// 1965): sums and differences of x[j] and x[j+4], a 4-point DFT of the sums
// (even bins) and one of the differences rotated by e^(−2πi·j/8) (odd bins).
func dft8(x *[8]complex64) (o [8]complex64) {
	a0, a1, a2, a3 := x[0]+x[4], x[1]+x[5], x[2]+x[6], x[3]+x[7]
	b0, b1, b2, b3 := x[0]-x[4], x[1]-x[5], x[2]-x[6], x[3]-x[7]
	c0, c1, c2, c3 := a0+a2, a0-a2, a1+a3, a1-a3
	jc3 := complex(-imag(c3), real(c3))
	o[0], o[4] = c0+c2, c0-c2
	o[2], o[6] = c1-jc3, c1+jc3
	jb2 := complex(-imag(b2), real(b2))
	d0, d1 := b0-jb2, b0+jb2
	e, f := b1-b3, b1+b3
	jf := complex(-imag(f), real(f))
	g, h := e-jf, e+jf
	g = complex(invSqrt2*real(g), invSqrt2*imag(g))
	h = complex(invSqrt2*real(h), invSqrt2*imag(h))
	o[1], o[5] = d0+g, d0-g
	o[3], o[7] = d1-h, d1+h
	return o
}

// load8 reads value i of the eight parts of x (split layout, step apart); the
// inverse transform exchanges parts k and 8−k.
func load8(x []complex64, step, i int, inv bool) (v [8]complex64) {
	for k := range v {
		j := k
		if inv && k > 0 {
			j = 8 - k
		}
		v[k] = GetSplit(x, j*step+i)
	}
	return v
}

// Radix8PassSplitGeneric is the pure Go reference of Radix8PassSplit.
func Radix8PassSplitGeneric(y, x []complex64, step, s int, tw []complex64, inv bool) {
	m := len(tw) / 7
	for p := range m {
		w := tw[7*p : 7*p+7]
		for q := range s {
			v := load8(x, step, s*p+q, inv)
			t := dft8(&v)
			o := 8*s*p + q
			SetSplit(y, o, t[0])
			for k := 1; k < 8; k++ {
				SetSplit(y, o+k*s, w[k-1]*t[k])
			}
		}
	}
}

// Radix8LastPassSplitGeneric is the pure Go reference of Radix8LastPassSplit.
func Radix8LastPassSplitGeneric(y, x []complex64, step int, inv bool) {
	s := len(y) / 8
	y = y[:8*s]
	for q := range s {
		v := load8(x, step, q, inv)
		t := dft8(&v)
		for k, c := range t {
			y[k*s+q] = c
		}
	}
}
