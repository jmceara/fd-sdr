//go:build amd64 && !purego

package simd

// magChunk bounds one kernel call so that its 32-bit lane sums cannot
// overflow (each lane adds two values ≤ Mag8Max per 8 or 16 samples).
const magChunk = 1 << 16

// magCU8SSE2 and magCU8AVX2 convert n samples (a multiple of 8 and of 16) and
// return the sum. k = [dcI, dcQ, Mag8Scale, 0.5, Mag8Max].
//
//go:noescape
func magCU8SSE2(dst *uint16, src *byte, n int, k *[5]float32) uint64

//go:noescape
func magCU8AVX2(dst *uint16, src *byte, n int, k *[5]float32) uint64

// gate24SSE2 writes n bytes of flags (eight positions each), gate24AVX2 n
// pairs of bytes.
//
//go:noescape
func gate24SSE2(dst *byte, m *uint16, n int, floor uint16)

//go:noescape
func gate24AVX2(dst *byte, m *uint16, n int, floor uint16)

func magnitudeCU8(dst []uint16, src []byte, dcI, dcQ float32) uint64 {
	n := len(dst)
	src = src[:2*n]
	m := 0
	var sum uint64
	if level != levelGeneric {
		k := [5]float32{dcI, dcQ, Mag8Scale, 0.5, Mag8Max}
		if level == levelAVX2 {
			for ; n-m >= 16; m += min(magChunk, (n-m)&^15) {
				sum += magCU8AVX2(&dst[m], &src[2*m], min(magChunk, (n-m)&^15), &k)
			}
		}
		for ; n-m >= 8; m += min(magChunk, (n-m)&^7) {
			sum += magCU8SSE2(&dst[m], &src[2*m], min(magChunk, (n-m)&^7), &k)
		}
	}
	if m < n {
		sum += MagnitudeCU8Generic(dst[m:], src[2*m:], dcI, dcQ)
	}
	return sum
}

func preambleGate24(dst []byte, m []uint16, floor uint16) {
	n := len(dst)
	b := 0
	if level == levelAVX2 && n >= 2 {
		b = n &^ 1
		gate24AVX2(&dst[0], &m[0], n/2, floor)
	}
	if level != levelGeneric && b < n {
		gate24SSE2(&dst[b], &m[8*b], n-b, floor)
		b = n
	}
	if b < n {
		PreambleGate24Generic(dst[b:], m[8*b:], floor)
	}
}
