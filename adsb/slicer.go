package adsb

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
	w0, w1, w2, w3 int32
	adv            int32 // samples to the first sample of the next bit
	next           int32 // its phase

	// In units of A/T: the mean of d for a 1 and for a 0 (the decision level
	// halfway between them), half the distance between them, and what the
	// neighbours add through the shared samples: before when the previous bit
	// is 0 (its pulse ends where this bit starts), after when the next is 1.
	mid, half, before, after float32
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
		out[p] = bitWeights{w0: int32(w[0]), w1: int32(w[1]), w2: int32(w[2]), w3: int32(w[3]),
			adv: int32((p + bitTicks) / perSample), next: int32((p + bitTicks) % perSample),
			mid: float32(one+zero) / 2, half: float32(one-zero) / 2, before: float32(before), after: float32(after)}
	}
	return out
}

// slice holds the decisions of one message at one start tick.
type slice struct {
	weights []bitWeights
	raw     [longBits]int32 // decision values d
	n       int             // bits read
	phase   int32           // of bit 0
	unit    float32         // A/T, the amplitude in the scale of the decision values

	// word[0] has bits 0…55 and word[1] bits 56…111, the first one highest.
	word [2]uint64
	// margin[k] adds the distances of the decision values of word k from
	// their level.
	margin [2]int32
}

const wordBits = shortBits

// glance is the clarity of the first glanceBits bits alone: enough to dismiss
// most of what only looked like a preamble, for a tenth of the work.
func (s *slice) glance(m []uint16, perSample, start int) float32 {
	idx, p := start/perSample, int32(start%perSample)
	var sum, half float32
	for range glanceBits {
		w := &s.weights[p]
		x := (*[4]uint16)(m[idx : idx+4])
		d := w.w0*int32(x[0]) + w.w1*int32(x[1]) + w.w2*int32(x[2]) + w.w3*int32(x[3])
		sum += abs32(float32(d) - (w.mid+(w.before+w.after)/2)*s.unit)
		half += w.half
		idx += int(w.adv)
		p = w.next
	}
	return sum / (half * s.unit)
}

const glanceBits = 10

// read decides the 56 bits of word k of the message whose data starts at tick
// start (from the first sample of m), against the mean decision level: the
// neighbours are unknown, so half of what each could add is assumed.
func (s *slice) read(m []uint16, perSample, start, k int) {
	var level [8]int32
	for p := range s.weights {
		w := &s.weights[p]
		level[p] = int32((w.mid + (w.before+w.after)/2) * s.unit)
	}
	if k == 0 {
		s.phase = int32(start % perSample)
	}
	t := start + k*wordBits*bitTicks
	idx, p := t/perSample, int32(t%perSample)
	raw := s.raw[k*wordBits : (k+1)*wordBits]
	var word uint64
	var margin int32
	for i := range raw {
		w := &s.weights[p]
		x := (*[4]uint16)(m[idx : idx+4])
		d := w.w0*int32(x[0]) + w.w1*int32(x[1]) + w.w2*int32(x[2]) + w.w3*int32(x[3])
		raw[i] = d
		e := level[p&7] - d // negative for a 1
		sign := e >> 31
		word = word<<1 | uint64(uint32(e)>>31)
		margin += (e ^ sign) - sign
		idx += int(w.adv)
		p = w.next
	}
	s.word[k], s.margin[k] = word, margin
	s.n = (k + 1) * wordBits
}

// clarity is the mean distance of the first n bits from their decision level,
// 1 for a clean message of the amplitude its preamble announced.
func (s *slice) clarity(n int) float32 {
	// The phase of the bits repeats after at most len(weights) of them.
	var half float32
	p := s.phase
	for range s.weights {
		half += s.weights[p].half
		p = s.weights[p].next
	}
	half /= float32(len(s.weights))
	sum := s.margin[0]
	if n > wordBits {
		sum += s.margin[1]
	}
	return float32(sum) / (float32(n) * half * s.unit)
}

// refine decides all bits again, each against the level that the current
// decisions about its neighbours give it, and reports whether any changed. At
// 2.4 MS/s this finds as much as sequence, in a quarter of the time.
func (s *slice) refine() (changed bool) {
	// level[p][2·previous+next]
	var level [8][4]int32
	for p := range s.weights {
		w := &s.weights[p]
		level[p] = [4]int32{
			int32((w.mid + w.before) * s.unit), int32((w.mid + w.before + w.after) * s.unit),
			int32(w.mid * s.unit), int32((w.mid + w.after) * s.unit)}
	}
	p := s.phase
	prev := uint64(1) // the preamble leaves silence before the first bit
	was := s.word
	for k := range s.n / wordBits {
		// bits: previous, the word, next.
		next := uint64(0)
		if k == 0 && s.n > wordBits {
			next = was[1] >> (wordBits - 1)
		}
		line := prev<<(wordBits+1) | was[k]<<1 | next
		prev = was[k] & 1
		var word uint64
		var margin int32
		for i, d := range s.raw[k*wordBits : (k+1)*wordBits] {
			win := line >> uint(wordBits-1-i)
			e := level[p&7][(win>>1)&2|win&1] - d
			sign := e >> 31
			word = word<<1 | uint64(uint32(e)>>31)
			margin += (e ^ sign) - sign
			p = s.weights[p].next
		}
		s.word[k], s.margin[k] = word, margin
	}
	return s.word != was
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
		weight[p] = 1 / float32(w.w0*w.w0+w.w1*w.w1+w.w2*w.w2+w.w3*w.w3)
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
	was := s.word
	s.word = [2]uint64{}
	for i := s.n - 1; i >= 0; i-- {
		this := v >> 1
		s.word[i/wordBits] |= uint64(this) << (wordBits - 1 - i%wordBits)
		v = from[i]>>v&1<<1 | this
	}
	return s.word != was
}

// certainty is the distance of bit i from its decision level.
func (s *slice) certainty(i int) float32 {
	p := (int(s.phase) + i*bitTicks) % len(s.weights)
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

func (s *slice) bit(i int) uint64 {
	return s.word[i/wordBits] >> (wordBits - 1 - i%wordBits) & 1
}

// weakShare: a wrong bit carries less than this share of the mean certainty.
const weakShare = 0.7

// weak reports whether bit i of n is an uncertain one.
func (s *slice) weak(i, n int) bool { return s.certainty(i) < weakShare*s.clarity(n) }

// pack writes the decisions as bytes, first bit first (§3.1.2.3.1).
func (s *slice) pack(dst *[14]byte) {
	for k, w := range s.word[:s.n/wordBits] {
		for i := range 7 {
			dst[7*k+i] = byte(w >> (48 - 8*i))
		}
	}
}
