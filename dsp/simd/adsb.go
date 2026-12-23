package simd

import "math"

// Kernels of the 1090 MHz receiver (package adsb): the magnitude of 8-bit IQ,
// the first test for a Mode S preamble and the bits of a reply. They work on
// integers and every implementation gives the same bits.

const (
	// Mag8Scale converts an amplitude in LSB of an 8-bit receiver to the units
	// of MagnitudeCU8: the full scale of one component (127.5) is 2040.
	Mag8Scale = 16
	// Mag8Max is the largest value MagnitudeCU8 writes. The sums of the other
	// kernels rely on it: 24 ticks of it, halved, still fit an int16.
	Mag8Max = 2730
	// Gate24Span is how many magnitudes past a position PreambleGate24 reads.
	Gate24Span = 32
	// SliceSpan is how many magnitudes SlicePPM24 may read past the last
	// sample a bit starts in.
	SliceSpan = 12
)

// DC8 converts the byte value of zero of one component to the units
// MagnitudeCU8 takes, 1/16 of an LSB.
func DC8(v float32) uint16 {
	return uint16(math.Round(float64(max(0, min(v, 255))) * Mag8Scale))
}

// MagnitudeCU8 writes the magnitude of interleaved offset-binary 8-bit I,Q,
//
//	dst[i] = min(16·√((I−dcI)² + (Q−dcQ)²), Mag8Max)
//
// within −3 % and +1 %: the larger component, or 7/8 of it plus half of the
// other when that is more. It returns the sum of dst. dcI and dcQ are the byte
// values of zero in 1/16 LSB (DC8). len(src) ≥ 2·len(dst).
func MagnitudeCU8(dst []uint16, src []byte, dcI, dcQ uint16) uint64 {
	return magnitudeCU8(dst, src, dcI, dcQ)
}

// MagnitudeCU8Generic is the reference of MagnitudeCU8.
func MagnitudeCU8Generic(dst []uint16, src []byte, dcI, dcQ uint16) uint64 {
	src = src[:2*len(dst)]
	var sum uint64
	for i := range dst {
		v := Magnitude8(src[2*i], src[2*i+1], dcI, dcQ)
		dst[i] = v
		sum += uint64(v)
	}
	return sum
}

// Magnitude8 is MagnitudeCU8 of one sample.
func Magnitude8(i, q byte, dcI, dcQ uint16) uint16 {
	x, y := uint16(i)*Mag8Scale, uint16(q)*Mag8Scale
	x, y = max(x, dcI)-min(x, dcI), max(y, dcQ)-min(y, dcQ)
	hi, lo := max(x, y), min(x, y)
	return min(max(hi, hi-hi>>3+lo>>1), Mag8Max)
}

// PreambleGate24 is the first test for a Mode S preamble (ICAO Annex 10
// Vol. IV §3.1.2.1.5.1.1: pulses of 0.5 µs starting at 0, 1.0, 3.5 and 4.5 µs,
// data from 8 µs on) in magnitudes at 2.4 MS/s. For every position j < 8·len(dst)
// it sets bit j%8 of dst[j/8] when, with x_k = m[j+k],
//
//	H > Q + rise, H > Q + ⌊Q/2⌋ + ⌊Q/8⌋ and min(e1, e2, e3, e4) > ⌊H/8⌋
//
// where e1…e4 are the pairs of samples each of the four pulses touches, for the
// better of the two ways it can fall on the sampling grid when the preamble
// starts inside sample j, H their sum and Q eight samples that are silent for
// every such start. With p_k = x_k + x_k+1:
//
//	e1 = p0, e2 = max(p2, p3), e3 = max(p8, p9), e4 = max(p10, p11)
//	Q = p6 + p13 + p15 + p17
//
// The last condition keeps out single strong pulses, of which the band is full.
// len(m) ≥ 8·len(dst)+Gate24Span and no value may exceed Mag8Max; rise ≤ 32767.
func PreambleGate24(dst []byte, m []uint16, rise uint16) {
	if len(dst) == 0 {
		return
	}
	_ = m[8*len(dst)+Gate24Span-1]
	preambleGate24(dst, m, rise)
}

// PreambleGate24Generic is the reference of PreambleGate24.
func PreambleGate24Generic(dst []byte, m []uint16, rise uint16) {
	for b := range dst {
		w := m[8*b : 8*b+8+18 : 8*b+8+18]
		var bits byte
		for j := range 8 {
			x := (*[19]uint16)(w[j : j+19])
			e1, e2 := x[0]+x[1], x[3]+max(x[2], x[4])
			e3, e4 := x[9]+max(x[8], x[10]), x[11]+max(x[10], x[12])
			h := e1 + e2 + e3 + e4
			q := x[6] + x[7] + x[13] + x[14] + x[15] + x[16] + x[17] + x[18]
			if h > q+max(rise, q>>1+q>>3) && min(e1, e2, e3, e4) > h>>3 {
				bits |= 1 << j
			}
		}
		dst[b] = bits
	}
}

// FitSpan is how many magnitudes FitPreamble24 reads.
const FitSpan = 22

// Fit24 is what FitPreamble24 finds.
type Fit24 struct {
	Score [5][4]int32 // by tick inside the sample, then sample
	Best  [4]int32    // the highest score of each sample
	Quiet [4]uint16   // sum of eight samples a preamble that starts in it leaves silent
}

// FitPreamble24 tells how well a preamble that starts at each of the 20 ticks
// of the first four samples of m explains them. Score[p][i] is for the one that
// starts p ticks into sample i: the filter matched to its four pulses (the
// ticks each sample has of them) less 24 ticks of the mean of the silence,
// times norm[p]. No magnitude may exceed Mag8Max.
func FitPreamble24(dst *Fit24, m []uint16, norm *[8]int32) {
	_ = m[FitSpan-1]
	fitPreamble24(dst, m, norm)
}

// FitPreamble24Generic is the reference of FitPreamble24.
func FitPreamble24Generic(dst *Fit24, m []uint16, norm *[8]int32) {
	m = m[:FitSpan]
	for i := range 4 {
		x := (*[19]uint16)(m[i : i+19])
		x0, x1, x2, x3, x4 := int32(x[0]), int32(x[1]), int32(x[2]), int32(x[3]), int32(x[4])
		x8, x9, x10, x11, x12 := int32(x[8]), int32(x[9]), int32(x[10]), int32(x[11]), int32(x[12])
		quiet := x[5] + x[6] + x[7] + x[14] + x[15] + x[16] + x[17] + x[18]
		// One tick later every pulse loses a tick of the sample it starts in and
		// gains one of the sample it ends in.
		s0 := 5*(x0+x11) + 3*(x2+x3+x8+x9) + x1 + x10 - 3*int32(quiet)
		a, b := x1-x0, x12-x11
		c := x3 - x2 + x9 - x8
		s1 := s0 + a + c + x12 - x10
		s2 := s1 + a + c + b
		s3 := s2 + a + b + x4 - x2 + x10 - x8
		s4 := s3 + a + b + x4 - x3 + x10 - x9
		s0, s1, s2, s3, s4 = s0*norm[0], s1*norm[1], s2*norm[2], s3*norm[3], s4*norm[4]
		dst.Score[0][i], dst.Score[1][i], dst.Score[2][i], dst.Score[3][i], dst.Score[4][i] = s0, s1, s2, s3, s4
		dst.Best[i], dst.Quiet[i] = max(s0, s1, s2, s3, s4), quiet
	}
}

// Energy is the sum of the squares of m, none above Mag8Max.
func Energy(m []uint16) uint64 { return energy(m) }

// EnergyGeneric is the reference of Energy.
func EnergyGeneric(m []uint16) uint64 {
	var sum uint64
	for _, v := range m {
		sum += uint64(uint32(v) * uint32(v))
	}
	return sum
}

// PPM24 describes the bits of a Mode S reply at 2.4 MS/s (Annex 10 Vol. IV
// §3.1.2.2.5.1: a pulse in the first half of a bit is a 1, in the second half
// a 0). Time is counted in ticks of 1/12 µs: a sample is 5 of them, a bit 12.
// A bit that starts p ticks into a sample is decided by Σ PPM24[p][k]·x_k over
// that sample and the next three: the ticks sample k has of the first half,
// less those of the second.
var PPM24 = [5][4]int16{{5, -3, -2, 0}, {4, -1, -3, 0}, {3, 1, -4, 0}, {2, 3, -5, 0}, {1, 5, -5, -1}}

// SlicePPM24 writes the decision values of len(raw) bits, a multiple of 8; the
// first one starts phase (0…4) ticks after the start of m[0]. No magnitude may
// exceed Mag8Max, and SliceSpan of them are needed after the last bit's.
func SlicePPM24(raw []int16, m []uint16, phase int) {
	if len(raw) == 0 {
		return
	}
	_ = m[(phase+12*(len(raw)-1))/5+SliceSpan]
	slicePPM24(raw, m, phase)
}

// SlicePPM24Generic is the reference of SlicePPM24.
func SlicePPM24Generic(raw []int16, m []uint16, phase int) {
	at, p := 0, phase
	for i := range raw {
		w := &PPM24[p%5]
		x := (*[4]uint16)(m[at : at+4])
		raw[i] = w[0]*int16(x[0]) + w[1]*int16(x[1]) + w[2]*int16(x[2]) + w[3]*int16(x[3])
		p += 12
		at += p / 5
		p %= 5
	}
}

// DecidePPM24 decides bits from their decision values: 1 where raw exceeds the
// level of the bit's phase (the last three are unused). dst gets them eight to
// a byte, first bit highest; the result is the sum of the distances to the
// levels. len(raw) = 8·len(dst).
func DecidePPM24(dst []byte, raw []int16, level *[8]int16, phase int) int32 {
	if len(dst) == 0 {
		return 0
	}
	_ = raw[8*len(dst)-1]
	return decidePPM24(dst, raw, level, phase)
}

// DecidePPM24Generic is the reference of DecidePPM24.
func DecidePPM24Generic(dst []byte, raw []int16, level *[8]int16, phase int) int32 {
	p := phase
	var sum int32
	for b := range dst {
		var v byte
		for _, d := range raw[8*b : 8*b+8] {
			e := int32(level[p%5]) - int32(d) // negative for a 1
			p += 2
			v = v<<1 | byte(uint32(e)>>31)
			sum += max(e, -e)
		}
		dst[b] = v
	}
	return sum
}

// LevelsPPM24 are the decision levels by phase when the neighbours of a bit are
// known: Mid, plus Before when the previous bit is 0 (its pulse ends where this
// bit starts), plus After when the next one is 1.
type LevelsPPM24 struct{ Mid, Before, After [8]int16 }

// RefinePPM24 is DecidePPM24 with the levels that the neighbours in was, an
// earlier decision about the same bits, give. Silence comes before the first
// bit and after the last one. dst and was must not overlap.
func RefinePPM24(dst, was []byte, raw []int16, lv *LevelsPPM24, phase int) int32 {
	if len(dst) == 0 {
		return 0
	}
	_, _ = raw[8*len(dst)-1], was[len(dst)-1]
	return refinePPM24(dst, was, raw, lv, phase)
}

// RefinePPM24Generic is the reference of RefinePPM24.
func RefinePPM24Generic(dst, was []byte, raw []int16, lv *LevelsPPM24, phase int) int32 {
	p := phase
	var sum int32
	line := uint32(1) // previous, this and the next byte
	for b := range dst {
		line = line<<8 | uint32(was[b])
		next := uint32(0)
		if b+1 < len(dst) {
			next = uint32(was[b+1]) >> 7
		}
		win := line<<1 | next
		var v byte
		for i, d := range raw[8*b : 8*b+8] {
			q := p % 5
			e := int32(lv.Mid[q]) - int32(d)
			if win>>(9-i)&1 == 0 {
				e += int32(lv.Before[q])
			}
			if win>>(7-i)&1 != 0 {
				e += int32(lv.After[q])
			}
			p += 2
			v = v<<1 | byte(uint32(e)>>31)
			sum += max(e, -e)
		}
		dst[b] = v
	}
	return sum
}
