//go:build arm64 && !purego

package simd

// magChunk bounds one kernel call so that its 32-bit lane sums cannot overflow.
const magChunk = 1 << 16

// magCU8NEON converts n samples (a multiple of 8) and returns the sum.
// k = [dcI, dcQ, Mag8Scale, 0.5, Mag8Max].
//
//go:noescape
func magCU8NEON(dst *uint16, src *byte, n int, k *[5]float32) uint64

// gate24NEON writes n bytes of flags, eight positions each.
//
//go:noescape
func gate24NEON(dst *byte, m *uint16, n int, floor uint16)

func magnitudeCU8(dst []uint16, src []byte, dcI, dcQ float32) uint64 {
	n := len(dst)
	src = src[:2*n]
	m := 0
	var sum uint64
	if level != levelGeneric {
		k := [5]float32{dcI, dcQ, Mag8Scale, 0.5, Mag8Max}
		for ; n-m >= 8; m += min(magChunk, (n-m)&^7) {
			sum += magCU8NEON(&dst[m], &src[2*m], min(magChunk, (n-m)&^7), &k)
		}
	}
	if m < n {
		sum += MagnitudeCU8Generic(dst[m:], src[2*m:], dcI, dcQ)
	}
	return sum
}

func preambleGate24(dst []byte, m []uint16, floor uint16) {
	if level == levelGeneric {
		PreambleGate24Generic(dst, m, floor)
		return
	}
	gate24NEON(&dst[0], &m[0], len(dst), floor)
}
