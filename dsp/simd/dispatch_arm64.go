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
func powerNEON(dst *float32, x *complex64, n int, scale float32)

//go:noescape
func magnitudeNEON(dst *float32, x *complex64, n int)

//go:noescape
func dotRCNEON(taps *float32, x *complex64, n int) (re, im float32)

//go:noescape
func cu8NEON(dst *complex64, src *byte, n int)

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
