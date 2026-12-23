//go:build amd64 && !purego

package simd

// magChunk bounds one kernel call so that its 32-bit lane sums cannot overflow.
const magChunk = 1 << 16

// magCU8SSE2 converts n samples (a multiple of 8) and returns the sum.
//
//go:noescape
func magCU8SSE2(dst *uint16, src *byte, n int, dcI, dcQ uint16) uint64

// gate24SSE2 writes n ≥ 1 bytes of flags, eight positions each.
//
//go:noescape
func gate24SSE2(dst *byte, m *uint16, n int, rise uint16)

// slicePPM24SSE2 writes n decision values, a multiple of 8.
//
//go:noescape
func slicePPM24SSE2(raw *int16, m *uint16, n, phase int)

// decidePPM24SSE2 and refinePPM24SSE2 decide n ≥ 1 bytes of bits. They take
// the levels from inTurn.
//
//go:noescape
func decidePPM24SSE2(dst *byte, raw *int16, n int, level *[16]int16, phase int) int32

//go:noescape
func refinePPM24SSE2(dst, was *byte, raw *int16, n int, lv *[3][16]int16, phase int) int32

// inTurn lays the levels of the five phases out in the order in which the bits
// take them, 0 2 4 1 3 and again, so that eight in a row are one load.
func inTurn(dst *[16]int16, lv *[8]int16) {
	a, b, c, d, e := lv[0], lv[2], lv[4], lv[1], lv[3]
	*dst = [16]int16{a, b, c, d, e, a, b, c, d, e, a, b, c, d, e, a}
}

func magnitudeCU8(dst []uint16, src []byte, dcI, dcQ uint16) uint64 {
	n := len(dst)
	src = src[:2*n]
	m := 0
	var sum uint64
	if level != levelGeneric {
		for ; n-m >= 8; m += min(magChunk, (n-m)&^7) {
			sum += magCU8SSE2(&dst[m], &src[2*m], min(magChunk, (n-m)&^7), dcI, dcQ)
		}
	}
	if m < n {
		sum += MagnitudeCU8Generic(dst[m:], src[2*m:], dcI, dcQ)
	}
	return sum
}

func preambleGate24(dst []byte, m []uint16, rise uint16) {
	if level == levelGeneric {
		PreambleGate24Generic(dst, m, rise)
		return
	}
	gate24SSE2(&dst[0], &m[0], len(dst), rise)
}

func slicePPM24(raw []int16, m []uint16, phase int) {
	if level == levelGeneric {
		SlicePPM24Generic(raw, m, phase)
		return
	}
	slicePPM24SSE2(&raw[0], &m[0], len(raw), phase)
}

func decidePPM24(dst []byte, raw []int16, lv *[8]int16, phase int) int32 {
	if level == levelGeneric {
		return DecidePPM24Generic(dst, raw, lv, phase)
	}
	var turn [16]int16
	inTurn(&turn, lv)
	return decidePPM24SSE2(&dst[0], &raw[0], len(dst), &turn, phase)
}

func refinePPM24(dst, was []byte, raw []int16, lv *LevelsPPM24, phase int) int32 {
	if level == levelGeneric {
		return RefinePPM24Generic(dst, was, raw, lv, phase)
	}
	var turn [3][16]int16
	inTurn(&turn[0], &lv.Mid)
	inTurn(&turn[1], &lv.Before)
	inTurn(&turn[2], &lv.After)
	return refinePPM24SSE2(&dst[0], &was[0], &raw[0], len(dst), &turn, phase)
}

func fitPreamble24(dst *Fit24, m []uint16, norm *[8]int32) { FitPreamble24Generic(dst, m, norm) }

func energy(m []uint16) uint64 { return EnergyGeneric(m) }
