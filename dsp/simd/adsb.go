package simd

import "math"

// Kernels of the 1090 MHz receiver (package adsb): the magnitude of 8-bit IQ
// and the first test for a Mode S preamble. Their results are integers and
// bit-identical on every implementation.

const (
	// Mag8Scale converts an amplitude in LSB of an 8-bit receiver to the units
	// of MagnitudeCU8: the full scale of one component (127.5) is 5737.5.
	Mag8Scale = 45
	// Mag8Max is the largest value MagnitudeCU8 writes. Eight of them add up
	// in a uint16, which PreambleGate24 relies on.
	Mag8Max = 8191
	// Gate24Span is how many magnitudes past a position PreambleGate24 reads.
	Gate24Span = 18
)

// MagnitudeCU8 writes the magnitude of interleaved offset-binary 8-bit I,Q:
//
//	dst[i] = min(round(45·√((I−dcI)² + (Q−dcQ)²)), 8191)
//
// (dcI and dcQ are the byte values of zero, 127.5 for a receiver without a DC
// offset) and returns the sum of dst. len(src) ≥ 2·len(dst).
func MagnitudeCU8(dst []uint16, src []byte, dcI, dcQ float32) uint64 {
	return magnitudeCU8(dst, src, dcI, dcQ)
}

// MagnitudeCU8Generic is the reference of MagnitudeCU8.
func MagnitudeCU8Generic(dst []uint16, src []byte, dcI, dcQ float32) uint64 {
	src = src[:2*len(dst)]
	var sum uint64
	for i := range dst {
		v := Magnitude8(src[2*i], src[2*i+1], dcI, dcQ)
		dst[i] = v
		sum += uint64(v)
	}
	return sum
}

// Magnitude8 is MagnitudeCU8 of one sample. Every product is converted to
// float32 so that no compiler fuses it into an addition.
func Magnitude8(i, q byte, dcI, dcQ float32) uint16 {
	x, y := float32(i)-dcI, float32(q)-dcQ
	p := float32(x*x) + float32(y*y)
	r := float32(float32(math.Sqrt(float64(p)))*Mag8Scale) + 0.5
	return uint16(min(r, Mag8Max))
}

// PreambleGate24 is the first test for a Mode S preamble (ICAO Annex 10
// Vol. IV §3.1.2.1.5.1.1: pulses of 0.5 µs starting at 0, 1.0, 3.5 and 4.5 µs,
// data from 8 µs on) in magnitudes at 2.4 MS/s. For every position j < 8·len(dst)
// it sets bit j%8 of dst[j/8] when, with x_k = m[j+k],
//
//	H > floor and H > Q + ⌊Q/2⌋
//
// where H adds the eight samples the four pulses touch, for the best of the
// three ways they can fall on the sampling grid when the preamble starts
// inside sample j:
//
//	H = x0+x1+x3+x9+x11 + max(x2+x8+max(x10, x12), x4+x10+x12)
//
// and Q adds eight samples that are silent for every start in sample j:
// Q = x5+x6+x7 + x14+…+x18. len(m) ≥ 8·len(dst)+Gate24Span and no value may
// exceed Mag8Max.
func PreambleGate24(dst []byte, m []uint16, floor uint16) {
	if len(dst) == 0 {
		return
	}
	_ = m[8*len(dst)+Gate24Span-1]
	preambleGate24(dst, m, floor)
}

// PreambleGate24Generic is the reference of PreambleGate24.
func PreambleGate24Generic(dst []byte, m []uint16, floor uint16) {
	for b := range dst {
		w := m[8*b : 8*b+8+Gate24Span : 8*b+8+Gate24Span]
		var bits byte
		for j := range 8 {
			x := (*[19]uint16)(w[j : j+19])
			h := uint32(x[0]) + uint32(x[1]) + uint32(x[3]) + uint32(x[9]) + uint32(x[11]) +
				uint32(max(x[2]+x[8]+max(x[10], x[12]), x[4]+x[10]+x[12]))
			if h <= uint32(floor) {
				continue
			}
			q := uint32(x[5]) + uint32(x[6]) + uint32(x[7]) +
				uint32(x[14]) + uint32(x[15]) + uint32(x[16]) + uint32(x[17]) + uint32(x[18])
			if h > min(q+q>>1, 0xFFFF) {
				bits |= 1 << j
			}
		}
		dst[b] = bits
	}
}
