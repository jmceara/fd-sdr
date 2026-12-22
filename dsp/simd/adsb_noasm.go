//go:build (!amd64 && !arm64) || purego

package simd

func magnitudeCU8(dst []uint16, src []byte, dcI, dcQ float32) uint64 {
	return MagnitudeCU8Generic(dst, src, dcI, dcQ)
}

func preambleGate24(dst []byte, m []uint16, floor uint16) { PreambleGate24Generic(dst, m, floor) }
