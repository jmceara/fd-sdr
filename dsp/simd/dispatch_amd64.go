//go:build amd64 && !purego

package simd

import "golang.org/x/sys/cpu"

// amd64 dispatch: SSE2 is part of the base architecture and always present;
// AVX2+FMA is chosen when the CPU and the OS (YMM state saved, XCR0) support
// both — golang.org/x/sys/cpu checks the OS part. The assembly kernels
// (kernels_amd64.s) process whole vectors only; the wrappers below hand the
// remaining tail to the generic code, so the assembly never reads or writes
// past the slices.

const (
	levelGeneric = iota
	levelSSE2
	levelAVX2
)

var levelNames = [...]string{"generic", "sse2", "avx2"}

// level is the active implementation; read on every call, written only by
// init and SetImpl.
var level = levelGeneric

// hasAVX2 is the hardware/OS capability, separate from the active level.
var hasAVX2 = cpu.X86.HasAVX2 && cpu.X86.HasFMA

func init() {
	if hasAVX2 {
		SetImpl("avx2")
	} else {
		SetImpl("sse2")
	}
}

func impls() []string {
	if hasAVX2 {
		return levelNames[:]
	}
	return levelNames[:levelAVX2]
}

func setImpl(name string) bool {
	for i, n := range impls() {
		if n == name {
			level = i
			return true
		}
	}
	return false
}

// Assembly kernels (kernels_amd64.s). n is a multiple of the kernel's block:
// radix4First/mul 2 (SSE2) or 4 (AVX2) complex; power/magnitude 4 or 8;
// dotRC 8; cu8 8; cs16 4 (SSE2) or 8 (AVX2). n may be 0. radix4Pass takes
// m ≥ 1 groups of s butterflies, s a multiple of 2 (SSE2) or 4 (AVX2).

//go:noescape
func radix4PassSSE2(y, a, b, c, d *complex64, s, m int, tw *complex64)

//go:noescape
func radix4PassAVX2(y, a, b, c, d *complex64, s, m int, tw *complex64)

//go:noescape
func radix4FirstSSE2(y, a, b, c, d, w1, w2, w3 *complex64, n int)

//go:noescape
func radix4FirstAVX2(y, a, b, c, d, w1, w2, w3 *complex64, n int)

//go:noescape
func mulSSE2(dst, a, b *complex64, n int)

//go:noescape
func mulAVX2(dst, a, b *complex64, n int)

//go:noescape
func powerSSE2(dst *float32, x *complex64, n int, scale float32)

//go:noescape
func powerAVX2(dst *float32, x *complex64, n int, scale float32)

//go:noescape
func magnitudeSSE2(dst *float32, x *complex64, n int)

//go:noescape
func magnitudeAVX2(dst *float32, x *complex64, n int)

//go:noescape
func dotRCSSE2(taps *float32, x *complex64, n int) (re, im float32)

//go:noescape
func dotRCAVX2(taps *float32, x *complex64, n int) (re, im float32)

//go:noescape
func cu8SSE2(dst *complex64, src *byte, n int)

//go:noescape
func cu8AVX2(dst *complex64, src *byte, n int)

//go:noescape
func cs16SSE2(dst *complex64, src *byte, n int)

//go:noescape
func cs16AVX2(dst *complex64, src *byte, n int)

func radix4Pass(y, a, b, c, d []complex64, s int, tw []complex64) {
	width := 0
	switch level {
	case levelAVX2:
		width = 4
	case levelSSE2:
		width = 2
	}
	if width == 0 || s <= 0 || s%width != 0 || len(a) < s {
		Radix4PassGeneric(y, a, b, c, d, s, tw)
		return
	}
	m := len(a) / s
	n := m * s
	a, b, c, d = a[:n], b[:n], c[:n], d[:n]
	y, tw = y[:4*n], tw[:3*m]
	if level == levelAVX2 {
		radix4PassAVX2(&y[0], &a[0], &b[0], &c[0], &d[0], s, m, &tw[0])
	} else {
		radix4PassSSE2(&y[0], &a[0], &b[0], &c[0], &d[0], s, m, &tw[0])
	}
}

// The split layout passes have no amd64 kernel: the FFT keeps its interleaved
// radix-4 plan here (SplitNative is false) and these run the generic code.
const splitNative = false

func radix4FirstPassSplit(y, a, b, c, d, tw []complex64) {
	Radix4FirstPassSplitGeneric(y, a, b, c, d, tw)
}

func radix4PassSplit(y, a, b, c, d []complex64, s int, tw []complex64) {
	Radix4PassSplitGeneric(y, a, b, c, d, s, tw)
}

func radix4LastPassSplit(y, a, b, c, d []complex64) { Radix4LastPassSplitGeneric(y, a, b, c, d) }

func radix8PassSplit(y, x []complex64, step, s int, tw []complex64, inv bool) {
	Radix8PassSplitGeneric(y, x, step, s, tw, inv)
}

func radix8LastPassSplit(y, x []complex64, step int, inv bool) {
	Radix8LastPassSplitGeneric(y, x, step, inv)
}

func radix4FirstPass(y, a, b, c, d, w1, w2, w3 []complex64) {
	n := len(a)
	var m int
	switch level {
	case levelAVX2:
		m = n &^ 3
	case levelSSE2:
		m = n &^ 1
	}
	if m > 0 {
		b, c, d = b[:n], c[:n], d[:n]
		w1, w2, w3 = w1[:n], w2[:n], w3[:n]
		y = y[:4*n]
		if level == levelAVX2 {
			radix4FirstAVX2(&y[0], &a[0], &b[0], &c[0], &d[0], &w1[0], &w2[0], &w3[0], m)
		} else {
			radix4FirstSSE2(&y[0], &a[0], &b[0], &c[0], &d[0], &w1[0], &w2[0], &w3[0], m)
		}
	}
	if m < n {
		radix4FirstFrom(y, a, b, c, d, w1, w2, w3, m)
	}
}

func mul(dst, a, b []complex64) {
	n := len(dst)
	var m int
	switch level {
	case levelAVX2:
		m = n &^ 3
	case levelSSE2:
		m = n &^ 1
	}
	if m > 0 {
		a, b = a[:n], b[:n]
		if level == levelAVX2 {
			mulAVX2(&dst[0], &a[0], &b[0], m)
		} else {
			mulSSE2(&dst[0], &a[0], &b[0], m)
		}
	}
	if m < n {
		MulGeneric(dst[m:], a[m:], b[m:])
	}
}

func power(dst []float32, x []complex64, scale float32) {
	n := len(dst)
	var m int
	switch level {
	case levelAVX2:
		m = n &^ 7
	case levelSSE2:
		m = n &^ 3
	}
	if m > 0 {
		x = x[:n]
		if level == levelAVX2 {
			powerAVX2(&dst[0], &x[0], m, scale)
		} else {
			powerSSE2(&dst[0], &x[0], m, scale)
		}
	}
	if m < n {
		PowerGeneric(dst[m:], x[m:], scale)
	}
}

func magnitude(dst []float32, x []complex64) {
	n := len(dst)
	var m int
	switch level {
	case levelAVX2:
		m = n &^ 7
	case levelSSE2:
		m = n &^ 3
	}
	if m > 0 {
		x = x[:n]
		if level == levelAVX2 {
			magnitudeAVX2(&dst[0], &x[0], m)
		} else {
			magnitudeSSE2(&dst[0], &x[0], m)
		}
	}
	if m < n {
		MagnitudeGeneric(dst[m:], x[m:])
	}
}

func dotRC(taps []float32, x []complex64) complex64 {
	n := len(taps)
	m := n &^ 7
	if level == levelGeneric || m == 0 {
		return DotRCGeneric(taps, x)
	}
	x = x[:n]
	var re, im float32
	if level == levelAVX2 {
		re, im = dotRCAVX2(&taps[0], &x[0], m)
	} else {
		re, im = dotRCSSE2(&taps[0], &x[0], m)
	}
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
		if level == levelAVX2 {
			cu8AVX2(&dst[0], &src[0], m)
		} else {
			cu8SSE2(&dst[0], &src[0], m)
		}
	}
	if m < n {
		CU8Generic(dst[m:], src[2*m:])
	}
}

func cs16(dst []complex64, src []byte) {
	n := len(dst)
	var m int
	switch level {
	case levelAVX2:
		m = n &^ 7
	case levelSSE2:
		m = n &^ 3
	}
	if m > 0 {
		src = src[:4*n]
		if level == levelAVX2 {
			cs16AVX2(&dst[0], &src[0], m)
		} else {
			cs16SSE2(&dst[0], &src[0], m)
		}
	}
	if m < n {
		CS16Generic(dst[m:], src[4*m:])
	}
}
