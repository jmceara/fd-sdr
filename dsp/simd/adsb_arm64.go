//go:build arm64 && !purego

package simd

// magChunk bounds one kernel call so that its 32-bit lane sums cannot overflow.
const magChunk = 1 << 16

// magCU8NEON converts n samples (a multiple of 16) and returns the sum.
//
//go:noescape
func magCU8NEON(dst *uint16, src *byte, n int, dcI, dcQ uint16) uint64

// gate24NEON writes n bytes of flags (a multiple of 4), eight positions each.
//
//go:noescape
func gate24NEON(dst *byte, m *uint16, n int, rise uint16)

// slicePPM24NEON writes n decision values, a multiple of 8.
//
//go:noescape
func slicePPM24NEON(raw *int16, m *uint16, n, phase int)

// decidePPM24NEON and refinePPM24NEON decide n ≥ 1 bytes of bits.
//
//go:noescape
func decidePPM24NEON(dst *byte, raw *int16, n int, level *[8]int16, phase int) int32

//go:noescape
func refinePPM24NEON(dst, was *byte, raw *int16, n int, lv *LevelsPPM24, phase int) int32

func magnitudeCU8(dst []uint16, src []byte, dcI, dcQ uint16) uint64 {
	n := len(dst)
	src = src[:2*n]
	m := 0
	var sum uint64
	if level != levelGeneric {
		for ; n-m >= 16; m += min(magChunk, (n-m)&^15) {
			sum += magCU8NEON(&dst[m], &src[2*m], min(magChunk, (n-m)&^15), dcI, dcQ)
		}
	}
	if m < n {
		sum += MagnitudeCU8Generic(dst[m:], src[2*m:], dcI, dcQ)
	}
	return sum
}

func preambleGate24(dst []byte, m []uint16, rise uint16) {
	n := 0
	if level != levelGeneric && len(dst) >= 4 {
		n = len(dst) &^ 3
		gate24NEON(&dst[0], &m[0], n, rise)
	}
	if n < len(dst) {
		PreambleGate24Generic(dst[n:], m[8*n:], rise)
	}
}

func slicePPM24(raw []int16, m []uint16, phase int) {
	if level == levelGeneric {
		SlicePPM24Generic(raw, m, phase)
		return
	}
	slicePPM24NEON(&raw[0], &m[0], len(raw), phase)
}

func decidePPM24(dst []byte, raw []int16, lv *[8]int16, phase int) int32 {
	if level == levelGeneric {
		return DecidePPM24Generic(dst, raw, lv, phase)
	}
	return decidePPM24NEON(&dst[0], &raw[0], len(dst), lv, phase)
}

func refinePPM24(dst, was []byte, raw []int16, lv *LevelsPPM24, phase int) int32 {
	if level == levelGeneric {
		return RefinePPM24Generic(dst, was, raw, lv, phase)
	}
	return refinePPM24NEON(&dst[0], &was[0], &raw[0], len(dst), lv, phase)
}
