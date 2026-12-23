package adsb

import "github.com/jmceara/fd-sdr/dsp/simd"

// The layout of a reply (ICAO Annex 10 Vol. IV §3.1.2.2.4 and §3.1.2.2.5), in
// ticks from the first edge of the preamble.
const (
	halfBit       = 6   // 0.5 µs
	bitTicks      = 12  // 1 µs
	preambleTicks = 96  // 8 µs
	shortBits     = 56  //
	longBits      = 112 //
	longTicks     = preambleTicks + longBits*bitTicks
)

// bitWeights is how to decide one bit that starts at a given phase, that is p
// ticks after the start of a sample.
//
// A pulse in the first half of the bit means 1, in the second half 0
// (§3.1.2.2.5.1). A sample holds the mean of the signal over its duration, so a pulse
// of amplitude A that covers o of its T ticks adds A·o/T to it. The decision
// value is d = Σ w_k·m_k with w_k = (ticks of the first half in sample k) −
// (ticks of the second half): the filter matched to the difference of the two
// symbols, blind to a constant level because the weights add up to zero.
type bitWeights struct {
	w0, w1, w2, w3 int16
	adv, next      int // samples to the first sample of the next bit, and its phase

	// In units of A/T: the mean of d for a 1 and for a 0 (the decision level
	// halfway between them), half the distance between them, and what the
	// neighbours add through the shared samples: before when the previous bit
	// is 0 (its pulse ends where this bit starts), after when the next is 1.
	mid, half, before, after float32
	mean                     float32 // the level when the neighbours are unknown: half of what each could add
}

// overlap is the common length of [a0, a1) and [b0, b1).
func overlap(a0, a1, b0, b1 int) int { return max(0, min(a1, b1)-max(a0, b0)) }

func buildWeights(perSample int) []bitWeights {
	out := make([]bitWeights, perSample)
	for p := range out {
		var w [4]int
		var one, zero, before, after int
		for k := range w {
			lo, hi := k*perSample, (k+1)*perSample
			first := overlap(lo, hi, p, p+halfBit)
			second := overlap(lo, hi, p+halfBit, p+bitTicks)
			w[k] = first - second
			one += first * w[k]
			zero += second * w[k]
			before += overlap(lo, hi, p-halfBit, p) * w[k]
			after += overlap(lo, hi, p+bitTicks, p+bitTicks+halfBit) * w[k]
		}
		out[p] = bitWeights{w0: int16(w[0]), w1: int16(w[1]), w2: int16(w[2]), w3: int16(w[3]),
			adv: (p + bitTicks) / perSample, next: (p + bitTicks) % perSample,
			mid: float32(one+zero) / 2, half: float32(one-zero) / 2, before: float32(before), after: float32(after),
			mean: float32(one+zero)/2 + float32(before+after)/2}
	}
	return out
}

// slice holds the decisions of one message at one start tick.
type slice struct {
	weights []bitWeights
	raw     [longBits]int16 // decision values d
	n       int             // bits read
	phase   int             // of bit 0
	unit    float32         // A/T, the amplitude in the scale of the decision values
	mean    [8]int16        // decision level by phase when the neighbours are unknown (2.4 MS/s)
	halves  float32         // Σ half over the phases, which the bits take in turns
	data    [longBits / 8]byte
	margin  [2]int32 // the distances of the decision values from their level, by half
}

const halfBytes = shortBits / 8

// levels is what the kernels take: mid, before and after in decision values.
func (s *slice) levels() (l simd.LevelsPPM24) {
	for p := range s.weights[:5] {
		w := &s.weights[p]
		l.Mid[p], l.Before[p], l.After[p] = toLevel(w.mid*s.unit), toLevel(w.before*s.unit), toLevel(w.after*s.unit)
	}
	return l
}

// setUnit tells the amplitude read decides with.
func (s *slice) setUnit(unit float32) {
	s.unit = unit
	if len(s.weights) == 5 {
		for p := range s.weights[:5] {
			s.mean[p] = toLevel(s.weights[p].mean * unit)
		}
	}
}

// toLevel cuts the fraction off; no real amplitude reaches the limits.
func toLevel(x float32) int16 { return int16(max(-15000, min(x, 15000))) }

// read decides half k (0 or 1) of the bits of the message whose data starts at
// tick start (from the first sample of m), against the mean decision level: the
// neighbours are unknown, so half of what each could add is assumed.
func (s *slice) read(m []uint16, start, k int) {
	per := len(s.weights)
	if k == 0 {
		s.phase = start % per
	}
	t := start + k*shortBits*bitTicks
	raw, dst := s.raw[k*shortBits:(k+1)*shortBits], s.data[k*halfBytes:(k+1)*halfBytes]
	s.n = (k + 1) * shortBits
	if per == 5 {
		simd.SlicePPM24(raw, m[t/5:], t%5)
		s.margin[k] = simd.DecidePPM24(dst, raw, &s.mean, t%5)
		return
	}
	at, p := t/per, t%per
	var margin float32
	for i := range raw {
		w := &s.weights[p]
		x := (*[4]uint16)(m[at : at+4])
		raw[i] = w.w0*int16(x[0]) + w.w1*int16(x[1]) + w.w2*int16(x[2]) + w.w3*int16(x[3])
		e := float32(raw[i]) - w.mean*s.unit
		dst[i/8] <<= 1
		if e > 0 {
			dst[i/8] |= 1
		}
		margin += abs32(e)
		at += w.adv
		p = w.next
	}
	s.margin[k] = int32(margin)
}

// clarity is the mean distance of the first n bits from their decision level,
// 1 for a clean message of the amplitude its preamble announced.
func (s *slice) clarity(n int) float32 {
	half := s.halves
	if len(s.weights) != 5 { // all bits have the same phase
		half = float32(len(s.weights)) * s.weights[s.phase].half
	}
	sum := s.margin[0]
	if n > shortBits {
		sum += s.margin[1]
	}
	return float32(sum) * float32(len(s.weights)) / (float32(n) * half * s.unit)
}

// refine decides all bits again, each against the level that the current
// decisions about its neighbours give it, and reports whether any changed. At
// 2.4 MS/s this finds as much as sequence, in a fraction of the time.
func (s *slice) refine() (changed bool) {
	was, lv := s.data, s.levels()
	s.margin = [2]int32{simd.RefinePPM24(s.data[:s.n/8], was[:], s.raw[:s.n], &lv, s.phase)}
	return s.data != was
}

// sequence decides all bits together: of all bit sequences, the one whose
// expected decision values, interference between neighbours included, are
// nearest to the ones read (the Viterbi algorithm over pairs of adjacent bits).
// At 2.0 MS/s every pulse of a message may be spread evenly over two samples,
// and then only the sequence tells the bits. It reports whether any changed.
func (s *slice) sequence() (changed bool) {
	// expect[p][4·previous+2·this+next], and the weight of an error at phase p.
	var expect [8][8]float32
	var weight [8]float32
	for p := range s.weights {
		w := &s.weights[p]
		for v := range 8 {
			e := w.mid - w.half
			if v&2 != 0 {
				e = w.mid + w.half
			}
			if v&4 == 0 {
				e += w.before
			}
			if v&1 != 0 {
				e += w.after
			}
			expect[p][v] = e * s.unit
		}
		weight[p] = 1 / float32(int(w.w0)*int(w.w0)+int(w.w1)*int(w.w1)+int(w.w2)*int(w.w2)+int(w.w3)*int(w.w3))
	}
	// cost[2·this+next] of the best sequence so far. The preamble leaves
	// silence before the first bit, as a previous 1 does.
	const never = float32(1e30)
	cost := [4]float32{never, never, 0, 0}
	var from [longBits]uint8 // bit v: the best previous bit of state v
	p := s.phase
	for i, d := range s.raw[:s.n] {
		e, w := &expect[p&7], weight[p&7]
		var x [8]float32
		for v := range x {
			q := float32(d) - e[v]
			x[v] = cost[v>>1] + q*q*w
		}
		var f uint8
		for v := range cost {
			cost[v] = x[v]
			if x[v+4] < x[v] {
				cost[v] = x[v+4]
				f |= 1 << v
			}
		}
		from[i] = f
		p = s.weights[p].next
	}
	// Silence follows the last bit, as a next 0 does.
	v := uint8(0)
	if cost[2] < cost[0] {
		v = 2
	}
	was := s.data
	clear(s.data[:s.n/8])
	for i := s.n - 1; i >= 0; i-- {
		this := v >> 1
		s.data[i/8] |= this << (7 - i%8)
		v = from[i]>>v&1<<1 | this
	}
	return s.data != was
}

// certainty is the distance of bit i from its decision level.
func (s *slice) certainty(i int) float32 {
	p := (s.phase + i*bitTicks) % len(s.weights)
	w := &s.weights[p]
	level := w.mid
	if i > 0 && s.bit(i-1) == 0 {
		level += w.before
	}
	if i+1 < s.n && s.bit(i+1) == 1 {
		level += w.after
	}
	return abs32(float32(s.raw[i])-level*s.unit) / (w.half * s.unit)
}

func (s *slice) bit(i int) byte { return s.data[i/8] >> (7 - i%8) & 1 }

// weakShare: a wrong bit carries less than this share of the mean certainty.
const weakShare = 0.7

// weak reports whether bit i of n is an uncertain one.
func (s *slice) weak(i, n int) bool { return s.certainty(i) < weakShare*s.clarity(n) }
