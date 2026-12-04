//go:build arm64 && !purego

package simd

// arm64 dispatch: NEON (ASIMD) is part of the base architecture, so it is the
// default with no run-time detection; "generic" stays selectable for tests and
// before/after benchmarks. The assembly kernels (kernels_arm64.s) process
// whole vectors only; the wrappers below hand the remaining tail to the
// generic code, so the assembly never reads or writes past the slices.

const (
	levelGeneric = iota
	levelNEON
)

var levelNames = [...]string{"generic", "neon"}

// level is the active implementation; read on every call, written only by
// init and SetImpl.
var level = levelGeneric

func init() { SetImpl("neon") }

func impls() []string { return levelNames[:] }

func setImpl(name string) bool {
	for i, n := range levelNames {
		if n == name {
			level = i
			return true
		}
	}
	return false
}

// Assembly kernels (kernels_arm64.s). n is a multiple of the kernel's block:
// radix4First, mul, power, magnitude, dotRC 4; cu8, cs16 8. n may be 0.
// radix4Pass takes m ≥ 1 groups of s butterflies, s a multiple of 4; so do
// the split layout passes (n and s multiples of 4, at least one step).

//go:noescape
func radix4PassNEON(y, a, b, c, d *complex64, s, m int, tw *complex64)

//go:noescape
func radix4FirstNEON(y, a, b, c, d, w1, w2, w3 *complex64, n int)

//go:noescape
func radix4FirstSplitNEON(y, a, b, c, d, tw *complex64, n int)

//go:noescape
func radix4PassSplitNEON(y, a, b, c, d *complex64, s, m int, tw *complex64)

//go:noescape
func radix4LastSplitNEON(y, a, b, c, d *complex64, s int)

//go:noescape
func radix8PassSplitNEON(y, x *complex64, step, s, m int, tw *complex64, inv int)

//go:noescape
func radix8LastSplitNEON(y, x *complex64, step, s, inv int)

//go:noescape
func mulNEON(dst, a, b *complex64, n int)

//go:noescape
func mulAccNEON(dst, a, b *complex64, n int)

//go:noescape
func powerNEON(dst *float32, x *complex64, n int, scale float32)

//go:noescape
func magnitudeNEON(dst *float32, x *complex64, n int)

//go:noescape
func dotRCNEON(taps *float32, x *complex64, n int) (re, im float32)

// dotRRNEON is Σ taps[k]·x[k] over n values (a multiple of 4), sixteen per
// pass in four vector sums.
//
//go:noescape
func dotRRNEON(taps, x *float32, n int) float32

// firRRStepNEON writes n ≥ 1 outputs of a w-tap FIR (w a multiple of 4,
// w ≥ 4) on x, step values apart, each summed exactly like dotRRNEON.
//
//go:noescape
func firRRStepNEON(dst, taps, x *float32, n, w, step int)

// nlms16NEON is NLMS16 over n ≥ 1 samples, k = [μ, 16, ε, 0].
//
//go:noescape
func nlms16NEON(w *[16]float32, line, x, y *float32, n int, k *[4]float32)

//go:noescape
func cu8NEON(dst *complex64, src *byte, n int)

// cu8AffineNEON converts n samples (a multiple of 16, at most cu8AffineMax)
// and writes the per-lane byte moments to acc: Σu_I, Σu_Q, Σu_I², Σu_Q²,
// Σu_I·u_Q, four lanes each. Each lane sums at most 256 samples, so every
// float32 sum is an exact integer (255²·256 < 2²⁴).
//
// firRCNEON computes n outputs (a multiple of 8) of a w-tap filter (w ≥ 1)
// from x (n+w−1 samples): eight outputs at a time, two taps per step.
//
//go:noescape
func firRCNEON(dst *complex64, taps *float32, x *complex64, n, w int)

// firRC1NEON computes n outputs (any n) one at a time, each with the same
// operations as firRCNEON: the outputs of a block do not depend on how it
// was cut into calls.
//
//go:noescape
func firRC1NEON(dst *complex64, taps *float32, x *complex64, n, w int)

// hornerNEON is Horner for n bins (a multiple of 8) and an even cols ≥ 2.
//
//go:noescape
func hornerNEON(dst, z *complex64, n, stride, cols int, w, h *complex64)

// cu8AffineColsNEON converts quads·64 samples (1 ≤ quads ≤ 16) into 16
// columns stride apart, starting at row 0 of cols (column 0), and writes the
// per-lane byte moments to acc like cu8AffineNEON.
//
//go:noescape
func cu8AffineColsNEON(cols *complex64, src *byte, quads, stride int, k *[8]float32, acc *[20]float32)

// cu8AffineColsNMNEON is cu8AffineColsNEON without the moments (any quads ≥ 0).
//
//go:noescape
func cu8AffineColsNMNEON(cols *complex64, src *byte, quads, stride int, k *[8]float32)

// hornerNEON2 is Horner for n bins (a multiple of 16), four groups of four
// bins per pass.
//
//go:noescape
func hornerNEON2(dst, z *complex64, n, stride, cols int, w, h *complex64)

//go:noescape
func cu8AffineNEON(dst *complex64, src *byte, n int, k *[8]float32, acc *[20]float32)

//go:noescape
func cs16NEON(dst *complex64, src *byte, n int)

func radix4Pass(y, a, b, c, d []complex64, s int, tw []complex64) {
	if level == levelGeneric || s <= 0 || s%4 != 0 || len(a) < s {
		Radix4PassGeneric(y, a, b, c, d, s, tw)
		return
	}
	m := len(a) / s
	n := m * s
	a, b, c, d = a[:n], b[:n], c[:n], d[:n]
	y, tw = y[:4*n], tw[:3*m]
	radix4PassNEON(&y[0], &a[0], &b[0], &c[0], &d[0], s, m, &tw[0])
}

func radix4FirstPass(y, a, b, c, d, w1, w2, w3 []complex64) {
	n := len(a)
	m := n &^ 3
	if level == levelGeneric {
		m = 0
	}
	if m > 0 {
		b, c, d = b[:n], c[:n], d[:n]
		w1, w2, w3 = w1[:n], w2[:n], w3[:n]
		y = y[:4*n]
		radix4FirstNEON(&y[0], &a[0], &b[0], &c[0], &d[0], &w1[0], &w2[0], &w3[0], m)
	}
	if m < n {
		radix4FirstFrom(y, a, b, c, d, w1, w2, w3, m)
	}
}

const splitNative = true

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func radix4FirstPassSplit(y, a, b, c, d, tw []complex64) {
	n := len(a)
	if level == levelGeneric || n == 0 || n%4 != 0 {
		Radix4FirstPassSplitGeneric(y, a, b, c, d, tw)
		return
	}
	b, c, d = b[:n], c[:n], d[:n]
	y, tw = y[:4*n], tw[:3*n]
	radix4FirstSplitNEON(&y[0], &a[0], &b[0], &c[0], &d[0], &tw[0], n)
}

func radix4PassSplit(y, a, b, c, d []complex64, s int, tw []complex64) {
	if level == levelGeneric || s <= 0 || s%4 != 0 || len(a) < s || len(a)%s != 0 {
		Radix4PassSplitGeneric(y, a, b, c, d, s, tw)
		return
	}
	n := len(a)
	m := n / s
	b, c, d = b[:n], c[:n], d[:n]
	y, tw = y[:4*n], tw[:3*m]
	radix4PassSplitNEON(&y[0], &a[0], &b[0], &c[0], &d[0], s, m, &tw[0])
}

func radix4LastPassSplit(y, a, b, c, d []complex64) {
	s := len(a)
	if level == levelGeneric || s == 0 || s%4 != 0 {
		Radix4LastPassSplitGeneric(y, a, b, c, d)
		return
	}
	b, c, d = b[:s], c[:s], d[:s]
	y = y[:4*s]
	radix4LastSplitNEON(&y[0], &a[0], &b[0], &c[0], &d[0], s)
}

func radix8PassSplit(y, x []complex64, step, s int, tw []complex64, inv bool) {
	m := len(tw) / 7
	if level == levelGeneric || m == 0 || s <= 0 || s%4 != 0 || step%4 != 0 || step < m*s {
		Radix8PassSplitGeneric(y, x, step, s, tw, inv)
		return
	}
	x, y = x[:7*step+m*s], y[:8*m*s]
	radix8PassSplitNEON(&y[0], &x[0], step, s, m, &tw[0], boolInt(inv))
}

func radix8LastPassSplit(y, x []complex64, step int, inv bool) {
	s := len(y) / 8
	if level == levelGeneric || s == 0 || s%4 != 0 || step%4 != 0 || step < s {
		Radix8LastPassSplitGeneric(y, x, step, inv)
		return
	}
	x, y = x[:7*step+s], y[:8*s]
	radix8LastSplitNEON(&y[0], &x[0], step, s, boolInt(inv))
}

func mul(dst, a, b []complex64) {
	n := len(dst)
	m := n &^ 3
	if level == levelGeneric {
		m = 0
	}
	if m > 0 {
		a, b = a[:n], b[:n]
		mulNEON(&dst[0], &a[0], &b[0], m)
	}
	if m < n {
		MulGeneric(dst[m:], a[m:], b[m:])
	}
}

func mulAcc(dst, a, b []complex64) {
	n := len(dst)
	m := n &^ 3
	if level == levelGeneric {
		m = 0
	}
	if m > 0 {
		a, b = a[:n], b[:n]
		mulAccNEON(&dst[0], &a[0], &b[0], m)
	}
	if m < n {
		MulAccGeneric(dst[m:], a[m:], b[m:])
	}
}

func power(dst []float32, x []complex64, scale float32) {
	n := len(dst)
	m := n &^ 3
	if level == levelGeneric {
		m = 0
	}
	if m > 0 {
		x = x[:n]
		powerNEON(&dst[0], &x[0], m, scale)
	}
	if m < n {
		PowerGeneric(dst[m:], x[m:], scale)
	}
}

func magnitude(dst []float32, x []complex64) {
	n := len(dst)
	m := n &^ 3
	if level == levelGeneric {
		m = 0
	}
	if m > 0 {
		x = x[:n]
		magnitudeNEON(&dst[0], &x[0], m)
	}
	if m < n {
		MagnitudeGeneric(dst[m:], x[m:])
	}
}

func dotRR(taps, x []float32) float32 {
	n := len(taps)
	m := n &^ 3
	if level == levelGeneric || m == 0 {
		return DotRRGeneric(taps, x)
	}
	x = x[:n]
	s := dotRRNEON(&taps[0], &x[0], m)
	for k := m; k < n; k++ {
		s += taps[k] * x[k]
	}
	return s
}

func nlms16(w *[16]float32, line, x, y []float32, mu, eps float32) {
	if level == levelGeneric {
		NLMS16Generic(w, line, x, y, mu, eps)
		return
	}
	k := [4]float32{mu, 16, eps}
	nlms16NEON(w, &line[0], &x[0], &y[0], len(x), &k)
}

func firRRStep(dst, taps, x []float32, step int) {
	n, w := len(dst), len(taps)
	if n == 0 {
		return
	}
	_ = x[(n-1)*step+w-1]
	if level == levelGeneric || w == 0 || w%4 != 0 || step < 1 {
		for j := range dst {
			dst[j] = dotRR(taps, x[j*step:])
		}
		return
	}
	firRRStepNEON(&dst[0], &taps[0], &x[0], n, w, step)
}

func dotRC(taps []float32, x []complex64) complex64 {
	n := len(taps)
	m := n &^ 3
	if level == levelGeneric || m == 0 {
		return DotRCGeneric(taps, x)
	}
	x = x[:n]
	re, im := dotRCNEON(&taps[0], &x[0], m)
	if m < n {
		return complex(re, im) + DotRCGeneric(taps[m:], x[m:])
	}
	return complex(re, im)
}

func cu8(dst []complex64, src []byte) {
	n := len(dst)
	m := n &^ 7
	if level == levelGeneric {
		m = 0
	}
	if m > 0 {
		src = src[:2*n]
		cu8NEON(&dst[0], &src[0], m)
	}
	if m < n {
		CU8Generic(dst[m:], src[2*m:])
	}
}

func cs16(dst []complex64, src []byte) {
	n := len(dst)
	m := n &^ 7
	if level == levelGeneric {
		m = 0
	}
	if m > 0 {
		src = src[:4*n]
		cs16NEON(&dst[0], &src[0], m)
	}
	if m < n {
		CS16Generic(dst[m:], src[4*m:])
	}
}

// cu8AffineMax is the most samples one cu8AffineNEON call takes.
const cu8AffineMax = 1024

func cu8Affine(dst []complex64, src []byte, k [5]float32) (m [5]float64) {
	n := len(dst)
	src = src[:2*n]
	if level == levelGeneric {
		return CU8AffineGeneric(dst, src, k)
	}
	kk := [8]float32{k[0], k[1], k[2], k[3], k[4]}
	var acc [20]float32
	off := 0
	for ; n-off >= 16; off += min(cu8AffineMax, (n-off)&^15) {
		c := min(cu8AffineMax, (n-off)&^15)
		cu8AffineNEON(&dst[off], &src[2*off], c, &kk, &acc)
		for j := range 5 {
			m[j] += float64(acc[4*j]) + float64(acc[4*j+1]) + float64(acc[4*j+2]) + float64(acc[4*j+3])
		}
	}
	if off < n {
		t := CU8AffineGeneric(dst[off:], src[2*off:], k)
		for j := range m {
			m[j] += t[j]
		}
	}
	return m
}

func firRC(dst []complex64, taps []float32, x []complex64) {
	n, w := len(dst), len(taps)
	if n == 0 || w == 0 {
		clear(dst)
		return
	}
	x = x[:n+w-1]
	m := n &^ 7
	if level == levelGeneric {
		m = 0
	}
	if m > 0 {
		firRCNEON(&dst[0], &taps[0], &x[0], m, w)
	}
	if m < n {
		if level == levelGeneric {
			for j := m; j < n; j++ {
				dst[j] = dotRC(taps, x[j:j+w])
			}
			return
		}
		firRC1NEON(&dst[m], &taps[0], &x[m], n-m, w)
	}
}

func horner(dst, z []complex64, stride, cols int, w, h []complex64) {
	n := len(dst)
	if n == 0 {
		return
	}
	w, h = w[:n], h[:n]
	_ = z[(cols-1)*stride+n-1]
	m := n &^ 7
	if level == levelGeneric || cols < 2 || cols%2 != 0 {
		m = 0
	}
	if m16 := m &^ 15; m16 > 0 {
		hornerNEON2(&dst[0], &z[0], m16, stride, cols, &w[0], &h[0])
		if m > m16 {
			hornerNEON(&dst[m16], &z[m16], m-m16, stride, cols, &w[m16], &h[m16])
		}
	} else if m > 0 {
		hornerNEON(&dst[0], &z[0], m, stride, cols, &w[0], &h[0])
	}
	if m < n {
		HornerGeneric(dst[m:], z[m:], stride, cols, w[m:], h[m:])
	}
}

func cu8AffineCols(cols []complex64, stride, p int, src []byte, k [5]float32) (m [5]float64) {
	n := len(src) / 2
	if n == 0 {
		return m
	}
	_ = cols[15*stride+(p+n-1)/16] // every position written is inside cols
	if level == levelGeneric {
		return CU8AffineColsGeneric(cols, stride, p, src, k)
	}
	add := func(t [5]float64) {
		for j := range m {
			m[j] += t[j]
		}
	}
	// Up to a row boundary, then whole blocks of 64 samples, then the rest.
	head := min(n, (16-p%16)%16)
	if head > 0 {
		add(CU8AffineColsGeneric(cols, stride, p, src[:2*head], k))
	}
	s := head
	kk := [8]float32{k[0], k[1], k[2], k[3], k[4]}
	var acc [20]float32
	for n-s >= 64 {
		quads := min(16, (n-s)/64)
		q := p + s
		cu8AffineColsNEON(&cols[q>>4], &src[2*s], quads, stride, &kk, &acc)
		for j := range 5 {
			m[j] += float64(acc[4*j]) + float64(acc[4*j+1]) + float64(acc[4*j+2]) + float64(acc[4*j+3])
		}
		s += 64 * quads
	}
	if s < n {
		add(CU8AffineColsGeneric(cols, stride, p+s, src[2*s:], k))
	}
	return m
}

func cu8AffineColsNM(cols []complex64, stride, p int, src []byte, k [5]float32) {
	n := len(src) / 2
	if n == 0 {
		return
	}
	_ = cols[15*stride+(p+n-1)/16]
	if level == levelGeneric {
		CU8AffineColsGeneric(cols, stride, p, src, k)
		return
	}
	head := min(n, (16-p%16)%16)
	if head > 0 {
		CU8AffineColsGeneric(cols, stride, p, src[:2*head], k)
	}
	s := head
	if quads := (n - s) / 64; quads > 0 {
		kk := [8]float32{k[0], k[1], k[2], k[3], k[4]}
		cu8AffineColsNMNEON(&cols[(p+s)>>4], &src[2*s], quads, stride, &kk)
		s += 64 * quads
	}
	if s < n {
		CU8AffineColsGeneric(cols, stride, p+s, src[2*s:], k)
	}
}
