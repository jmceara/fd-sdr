//go:build (!amd64 && !arm64) || purego

package simd

func magnitudeCU8(dst []uint16, src []byte, dcI, dcQ uint16) uint64 {
	return MagnitudeCU8Generic(dst, src, dcI, dcQ)
}

func preambleGate24(dst []byte, m []uint16, rise uint16) { PreambleGate24Generic(dst, m, rise) }

func slicePPM24(raw []int16, m []uint16, phase int) { SlicePPM24Generic(raw, m, phase) }

func decidePPM24(dst []byte, raw []int16, level *[8]int16, phase int) int32 {
	return DecidePPM24Generic(dst, raw, level, phase)
}

func refinePPM24(dst, was []byte, raw []int16, lv *LevelsPPM24, phase int) int32 {
	return RefinePPM24Generic(dst, was, raw, lv, phase)
}

func fitPreamble24(dst *Fit24, m []uint16, norm *[8]int32) { FitPreamble24Generic(dst, m, norm) }

func energy(m []uint16) uint64 { return EnergyGeneric(m) }
