package simd

import (
	"encoding/binary"
	"math"
)

// Radix4PassGeneric is the pure Go reference of Radix4Pass.
func Radix4PassGeneric(y, a, b, c, d []complex64, s int, tw []complex64) {
	m := len(a) / s
	for p := range m {
		lo, hi := s*p, s*(p+1)
		butterfly4(y[4*lo:4*hi], a[lo:hi], b[lo:hi], c[lo:hi], d[lo:hi], tw[3*p], tw[3*p+1], tw[3*p+2])
	}
}

// butterfly4 is one group of Radix4Pass: s = len(a) butterflies sharing the
// twiddles w1, w2, w3, outputs at o[k·s+q].
func butterfly4(o, a, b, c, d []complex64, w1, w2, w3 complex64) {
	s := len(a)
	b, c, d = b[:s], c[:s], d[:s]
	o0, o1, o2, o3 := o[:s], o[s:2*s], o[2*s:3*s], o[3*s:4*s]
	for q := range a {
		apc, amc := a[q]+c[q], a[q]-c[q]
		bpd, bmd := b[q]+d[q], b[q]-d[q]
		jb := complex(-imag(bmd), real(bmd))
		o0[q] = apc + bpd
		o1[q] = w1 * (amc - jb)
		o2[q] = w2 * (apc - bpd)
		o3[q] = w3 * (amc + jb)
	}
}

// Radix4FirstPassGeneric is the pure Go reference of Radix4FirstPass.
func Radix4FirstPassGeneric(y, a, b, c, d, w1, w2, w3 []complex64) {
	radix4FirstFrom(y, a, b, c, d, w1, w2, w3, 0)
}

// radix4FirstFrom runs Radix4FirstPass for p ≥ p0 only; the vector paths use
// it for the groups left over after their vector loop.
func radix4FirstFrom(y, a, b, c, d, w1, w2, w3 []complex64, p0 int) {
	m := len(a)
	b, c, d = b[:m], c[:m], d[:m]
	w1, w2, w3 = w1[:m], w2[:m], w3[:m]
	y = y[:4*m]
	for p := p0; p < m; p++ {
		apc, amc := a[p]+c[p], a[p]-c[p]
		bpd, bmd := b[p]+d[p], b[p]-d[p]
		jb := complex(-imag(bmd), real(bmd))
		y[4*p] = apc + bpd
		y[4*p+1] = w1[p] * (amc - jb)
		y[4*p+2] = w2[p] * (apc - bpd)
		y[4*p+3] = w3[p] * (amc + jb)
	}
}

// MulGeneric is the pure Go reference of Mul.
func MulGeneric(dst, a, b []complex64) {
	a, b = a[:len(dst)], b[:len(dst)]
	for i := range dst {
		dst[i] = a[i] * b[i]
	}
}

// PowerGeneric is the pure Go reference of Power. The float32 conversions
// keep each product rounded (Go may otherwise fuse a·a + b·b into one FMA, as
// it does on arm64), so every architecture and the vector kernels compute the
// same operations.
func PowerGeneric(dst []float32, x []complex64, scale float32) {
	x = x[:len(dst)]
	for i, v := range x {
		dst[i] = (float32(real(v)*real(v)) + float32(imag(v)*imag(v))) * scale
	}
}

// MagnitudeGeneric is the pure Go reference of Magnitude.
func MagnitudeGeneric(dst []float32, x []complex64) {
	x = x[:len(dst)]
	for i, v := range x {
		dst[i] = float32(math.Sqrt(float64(float32(real(v)*real(v)) + float32(imag(v)*imag(v)))))
	}
}

// DotRCGeneric is the pure Go reference of DotRC: four independent partial
// sums per component, summed in a fixed order.
//
// Ported from SatWebReceiver crates/swr-dsp/src/simd.rs scalar_dot_real_complex
// (relicensed under Apache-2.0 by its author).
func DotRCGeneric(taps []float32, x []complex64) complex64 {
	n := len(taps)
	x = x[:n]
	var r0, r1, r2, r3, i0, i1, i2, i3 float32
	k := 0
	for ; k+4 <= n; k += 4 {
		h0, h1, h2, h3 := taps[k], taps[k+1], taps[k+2], taps[k+3]
		a, b, c, d := x[k], x[k+1], x[k+2], x[k+3]
		r0 += h0 * real(a)
		i0 += h0 * imag(a)
		r1 += h1 * real(b)
		i1 += h1 * imag(b)
		r2 += h2 * real(c)
		i2 += h2 * imag(c)
		r3 += h3 * real(d)
		i3 += h3 * imag(d)
	}
	for ; k < n; k++ {
		r0 += taps[k] * real(x[k])
		i0 += taps[k] * imag(x[k])
	}
	return complex((r0+r1)+(r2+r3), (i0+i1)+(i2+i3))
}

// cu8LUT maps an offset-binary byte to x/127.5 − 1 (0 → −1, 255 → +1, centre
// 127.5 → 0). A 256-entry table is cheaper than a subtract and a multiply per
// component in scalar code. The vector paths compute
// (x − 127.5)/127.5 in float32, which equals this table bit for bit for all 256
// values (equiv_test.go checks it).
//
// Ported from SatWebReceiver crates/swr-dsp/src/convert.rs (relicensed under
// Apache-2.0 by its author).
var cu8LUT = func() (t [256]float32) {
	for i := range t {
		t[i] = float32((float64(i) - 127.5) / 127.5)
	}
	return t
}()

// CU8Value returns the float value of one offset-binary component.
func CU8Value(b byte) float32 { return cu8LUT[b] }

// cs16Scale maps a signed 16-bit component to [−1, 1).
const cs16Scale = 1.0 / 32768.0

// CU8Generic is the pure Go reference of CU8.
func CU8Generic(dst []complex64, src []byte) {
	src = src[:2*len(dst)]
	for i := range dst {
		dst[i] = complex(cu8LUT[src[2*i]], cu8LUT[src[2*i+1]])
	}
}

// CS16Generic is the pure Go reference of CS16.
func CS16Generic(dst []complex64, src []byte) {
	src = src[:4*len(dst)]
	for i := range dst {
		re := int16(binary.LittleEndian.Uint16(src[4*i:]))
		im := int16(binary.LittleEndian.Uint16(src[4*i+2:]))
		dst[i] = complex(float32(re)*cs16Scale, float32(im)*cs16Scale)
	}
}
