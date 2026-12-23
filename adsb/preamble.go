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
	// gain[p] turns such a score into the pulse amplitude.
	norm [8]int32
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
		pr.gain[p] = float32(perSample) / float32(squares) / float32(pr.norm[p])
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

// maxRun is how many consecutive positions of one preamble are looked at.
const maxRun = 6

// starts holds how well a preamble that starts at each tick of a run explains
// the samples: the normalised matched filter of its four pulses over the
// silence. The right start has the highest.
type starts [(maxRun + 3) / 4]struct {
	simd.Fit24
	sixth [4]int32 // the scores of phase 5, which only 2.0 MS/s has
}

// at is the score of the start at phase p of position i of the run.
func (s *starts) at(i, p int) *int32 {
	b := &s[i>>2&1]
	if p >= len(b.Score) {
		return &b.sixth[i&3]
	}
	return &b.Score[p][i&3]
}

// silence is the sum of the eight samples between and after the pulses of a
// preamble that starts in position i of the run.
func (s *starts) silence(i int) uint16 { return s[i>>2&1].Quiet[i&3] }

// best returns the highest score of a run and where it is, the first of equals.
func (s *starts) best(run, phases int) (i, p int, top int32) {
	top = math.MinInt32
	for k := range min(run, maxRun) {
		for q := range phases {
			if v := *s.at(k, q); v > top {
				i, p, top = k, q, v
			}
		}
	}
	return i, p, top
}

// fit fills the scores of the run positions from j and returns the best start.
func (pr *preamble) fit(s *starts, m []uint16, j, run int) (i, p int, top int32) {
	run = min(run, maxRun)
	if pr.perSample != 5 {
		pr.fit20(s, m, j, run)
		return s.best(run, pr.perSample)
	}
	top = math.MinInt32
	for k := 0; k < run; k += 4 {
		b := &s[k>>2&1].Fit24
		simd.FitPreamble24(b, m[j+k:], &pr.norm)
		for q, v := range b.Best[:min(4, run-k)] {
			if v > top {
				i, top = k+q, v
			}
		}
	}
	for p < 4 && *s.at(i, p) != top {
		p++
	}
	return i, p, top
}

func (pr *preamble) fit20(s *starts, m []uint16, j, run int) {
	for i := range run {
		x := (*[gateSpan]uint16)(m[j+i : j+i+gateSpan])
		quiet := x[4] + x[5] + x[6] + x[11] + x[12] + x[13] + x[14] + x[15]
		s[i>>2&1].Quiet[i&3] = quiet
		for p := range pr.perSample {
			sum := -3 * int32(quiet)
			for _, t := range pr.taps[p] {
				k := t.at & 15
				sum += t.w0*int32(x[k]) + t.w1*int32(x[k+1])
			}
			*s.at(i, p) = sum * pr.norm[p]
		}
	}
}

// amplitude is the pulse amplitude a score at phase p stands for.
func (pr *preamble) amplitude(score int32, p int) float32 {
	return float32(score) * pr.gain[p]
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
