package adsb

import (
	"math"

	"github.com/jmceara/fd-sdr/dsp/simd"
)

// The preamble (ICAO Annex 10 Vol. IV §3.1.2.2.4.1): four pulses of 0.5 µs
// whose first edges are at 0, 1.0, 3.5 and 4.5 µs; the data starts at 8 µs.
var pulseTicks = [4]int{0, 12, 42, 54}

// gateSpan bounds the samples a preamble test reads from its start.
const gateSpan = 20

// tap is the two samples a pulse falls on and how many ticks of it each holds.
type tap struct {
	at     int32
	w0, w1 int32
}

// preamble finds message starts: gate marks where one may be, for all samples
// at once, and fit tells where exactly and how strong.
type preamble struct {
	perSample int
	// taps[p] are the pulses of a preamble that starts p ticks into a sample.
	taps [6][4]tap
	// norm[p]/normOne makes Σ (ticks·magnitude) comparable between phases, and
	// gain[p] turns the sum itself into the pulse amplitude.
	norm [6]int32
	gain [6]float32
}

const normOne = 1024

func newPreamble(perSample int) preamble {
	pr := preamble{perSample: perSample}
	for p := range perSample {
		var squares int
		for i, t := range pulseTicks {
			at := (p + t) / perSample
			first := overlap(p+t, p+t+halfBit, at*perSample, (at+1)*perSample)
			pr.taps[p][i] = tap{at: int32(at), w0: int32(first), w1: int32(halfBit - first)}
			squares += first*first + (halfBit-first)*(halfBit-first)
		}
		// A sample with o ticks of a pulse of amplitude A holds A·o/T, so the
		// matched filter Σ o·m gives A·Σo²/T.
		pr.norm[p] = int32(math.Round(normOne / math.Sqrt(float64(squares))))
		pr.gain[p] = float32(perSample) / float32(squares)
	}
	return pr
}

// gate sets bit j%8 of dst[j/8] for every position j that may start a
// preamble inside sample j: eight samples that hold the pulses against eight
// that are silent. rise is the least difference of their sums.
func (pr *preamble) gate(dst []byte, m []uint16, rise uint16) {
	if pr.perSample == 5 {
		simd.PreambleGate24(dst, m, rise)
		return
	}
	gate20(dst, m, rise)
}

// gate20 is the test of simd.PreambleGate24 on the grid of 2.0 MS/s, where
// every edge of the preamble falls on the same phase: the pulses touch samples
// 0-1, 2-3, 7-8 and 9-10, and 4…6 and 11…15 are silent for every start inside
// sample 0.
func gate20(dst []byte, m []uint16, rise uint16) {
	for b := range dst {
		w := m[8*b : 8*b+8+gateSpan]
		var bits byte
		for j := range 8 {
			x := (*[16]uint16)(w[j : j+16])
			e1, e2, e3, e4 := uint32(x[0])+uint32(x[1]), uint32(x[2])+uint32(x[3]), uint32(x[7])+uint32(x[8]), uint32(x[9])+uint32(x[10])
			h := e1 + e2 + e3 + e4
			q := uint32(x[4]) + uint32(x[5]) + uint32(x[6]) +
				uint32(x[11]) + uint32(x[12]) + uint32(x[13]) + uint32(x[14]) + uint32(x[15])
			if h > q+max(uint32(rise), q>>1+q>>3) && min(e1, e2, e3, e4) > h>>3 {
				bits |= 1 << j
			}
		}
		dst[b] = bits
	}
}

// silence is the sum of eight samples between and after the pulses of a
// preamble starting inside sample j.
func (pr *preamble) silence(m []uint16, j int) int32 {
	x := (*[gateSpan]uint16)(m[j : j+gateSpan])
	if pr.perSample == 5 {
		return int32(x[5]) + int32(x[6]) + int32(x[7]) + int32(x[14]) + int32(x[15]) + int32(x[16]) + int32(x[17]) + int32(x[18])
	}
	return int32(x[4]) + int32(x[5]) + int32(x[6]) + int32(x[11]) + int32(x[12]) + int32(x[13]) + int32(x[14]) + int32(x[15])
}

// maxRun is how many consecutive positions of one preamble are looked at.
const maxRun = 6

// starts holds how well a preamble that starts at each tick of a run explains
// the samples: the normalised matched filter of its four pulses over the
// silence. The right start has the highest.
type starts [maxRun * 6]int32

// fit fills the scores of the run positions from j and returns the best tick.
func (pr *preamble) fit(score *starts, m []uint16, j, run int) (best int) {
	if pr.perSample != 5 {
		return pr.fit20(score, m, j, run)
	}
	top := int32(math.MinInt32)
	n0, n1, n2, n3, n4 := pr.norm[0], pr.norm[1], pr.norm[2], pr.norm[3], pr.norm[4]
	for i := range min(run, maxRun) {
		x := (*[gateSpan]uint16)(m[j+i : j+i+gateSpan])
		x0, x1, x2, x3, x4 := int32(x[0]), int32(x[1]), int32(x[2]), int32(x[3]), int32(x[4])
		x8, x9, x10, x11, x12 := int32(x[8]), int32(x[9]), int32(x[10]), int32(x[11]), int32(x[12])
		quiet := int32(x[5]) + int32(x[6]) + int32(x[7]) + int32(x[14]) + int32(x[15]) + int32(x[16]) + int32(x[17]) + int32(x[18])
		// Σ taps at phase 0, less 24 ticks of silence. One tick later every
		// pulse loses a tick of the sample it starts in and gains one of the
		// sample it ends in.
		s0 := 5*(x0+x11) + 3*(x2+x3+x8+x9) + x1 + x10 - 3*quiet
		a, b := x1-x0, x12-x11
		c := x3 - x2 + x9 - x8
		s1 := s0 + a + c + x12 - x10
		s2 := s1 + a + c + b
		s3 := s2 + a + b + x4 - x2 + x10 - x8
		s4 := s3 + a + b + x4 - x3 + x10 - x9
		out := (*[5]int32)(score[5*i : 5*i+5])
		s0, s1, s2, s3, s4 = s0*n0, s1*n1, s2*n2, s3*n3, s4*n4
		out[0], out[1], out[2], out[3], out[4] = s0, s1, s2, s3, s4
		if max(s0, s1, s2, s3, s4) > top {
			for p, v := range out {
				if v > top {
					top, best = v, 5*i+p
				}
			}
		}
	}
	return best
}

func (pr *preamble) fit20(score *starts, m []uint16, j, run int) (best int) {
	for i := range min(run, maxRun) {
		x := (*[gateSpan]uint16)(m[j+i : j+i+gateSpan])
		quiet := 3 * pr.silence(m, j+i)
		for p := range pr.perSample {
			sum := -quiet
			for _, t := range pr.taps[p] {
				k := t.at & 15
				sum += t.w0*int32(x[k]) + t.w1*int32(x[k+1])
			}
			t := i*pr.perSample + p
			score[t] = sum * pr.norm[p]
			if score[t] > score[best] {
				best = t
			}
		}
	}
	return best
}

// amplitude is the pulse amplitude a score at phase p stands for.
func (pr *preamble) amplitude(score int32, p int) float32 {
	return float32(score) / float32(pr.norm[p]) * pr.gain[p]
}

// weakest is the amplitude of the weakest of the four pulses, by their energy.
func (pr *preamble) weakest(m []uint16, j, p int) float32 {
	least := uint32(1 << 31)
	for _, t := range pr.taps[p] {
		k := j + int(t.at)
		least = min(least, uint32(m[k])+uint32(m[k+1]))
	}
	return float32(least) * float32(pr.perSample) / halfBit
}
