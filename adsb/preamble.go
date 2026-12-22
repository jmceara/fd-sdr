package adsb

import (
	"math"

	"github.com/jmceara/fd-sdr/dsp/simd"
)

// The preamble (ICAO Annex 10 Vol. IV §3.1.2.2.4.1): four pulses of 0.5 µs
// whose first edges are at 0, 1.0, 3.5 and 4.5 µs; the data starts at 8 µs.
var pulseTicks = [4]int{0, 12, 42, 54}

// gateSpan bounds the samples a preamble test reads from its start.
const gateSpan = simd.Gate24Span + 2

// tap is the two samples a pulse falls on and how many ticks of it each holds.
type tap struct {
	at     int32
	w0, w1 int32
}

// preamble finds message starts. It works in three steps, each dearer and
// stricter than the one before: gate, four and fit.
type preamble struct {
	perSample int
	// taps[p] are the pulses of a preamble that starts p ticks into a sample.
	taps [6][4]tap
	// norm[p] makes Σ (ticks·magnitude) comparable between phases, and gain[p]
	// turns that into the pulse amplitude.
	norm, gain [6]float32
}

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
		energy := math.Sqrt(float64(squares))
		pr.norm[p] = float32(1 / energy)
		pr.gain[p] = float32(float64(perSample) / energy)
	}
	return pr
}

// gate sets bit j%8 of dst[j/8] for every position j that may start a
// preamble inside sample j: eight samples that hold the pulses against eight
// that are silent. floor is the least sum of the former.
func (pr *preamble) gate(dst []byte, m []uint16, floor uint16) {
	if pr.perSample == 5 {
		simd.PreambleGate24(dst, m, floor)
		return
	}
	gate20(dst, m, floor)
}

// gate20 is the test of simd.PreambleGate24 on the grid of 2.0 MS/s, where
// every edge of the preamble falls on the same phase: the pulses touch samples
// 0-1, 2-3, 7-8 and 9-10, and 4…6 and 11…15 are silent for every start inside
// sample 0.
func gate20(dst []byte, m []uint16, floor uint16) {
	for b := range dst {
		w := m[8*b : 8*b+8+gateSpan]
		var bits byte
		for j := range 8 {
			x := (*[16]uint16)(w[j : j+16])
			h := uint32(x[0]) + uint32(x[1]) + uint32(x[2]) + uint32(x[3]) +
				uint32(x[7]) + uint32(x[8]) + uint32(x[9]) + uint32(x[10])
			if h <= uint32(floor) {
				continue
			}
			q := uint32(x[4]) + uint32(x[5]) + uint32(x[6]) +
				uint32(x[11]) + uint32(x[12]) + uint32(x[13]) + uint32(x[14]) + uint32(x[15])
			if h > q+q>>1 {
				bits |= 1 << j
			}
		}
		dst[b] = bits
	}
}

// four reports whether all four pulses of a preamble starting inside sample j
// are there. The gate only adds them up, which one strong pulse of another
// message is enough to pass. The peak sample of a pulse holds 0.6 to 1 of its
// amplitude depending on the phase, so the weakest may be well under the mean.
func (pr *preamble) four(m []uint16, j int) bool {
	x := (*[gateSpan]uint16)(m[j : j+gateSpan])
	a := uint32(max(x[0], x[1]))
	var b, c, d uint32
	if pr.perSample == 5 {
		b, c, d = uint32(max(x[2], x[3], x[4])), uint32(max(x[8], x[9], x[10])), uint32(max(x[10], x[11], x[12]))
	} else {
		b, c, d = uint32(max(x[2], x[3])), uint32(max(x[7], x[8])), uint32(max(x[9], x[10]))
	}
	return 10*min(a, b, c, d) > a+b+c+d
}

// silence is the mean level of the samples between and after the pulses of a
// preamble starting inside sample j.
func (pr *preamble) silence(m []uint16, j int) float32 {
	x := (*[gateSpan]uint16)(m[j : j+gateSpan])
	if pr.perSample == 5 {
		return float32(uint32(x[5])+uint32(x[6])+uint32(x[7])+uint32(x[14])+
			uint32(x[15])+uint32(x[16])+uint32(x[17])+uint32(x[18])) / 8
	}
	return float32(uint32(x[4])+uint32(x[5])+uint32(x[6])+uint32(x[11])+
		uint32(x[12])+uint32(x[13])+uint32(x[14])+uint32(x[15])) / 8
}

// fit is how well a preamble that starts p ticks into sample j explains the
// samples (the normalised matched filter of the four pulses over the silence):
// the right start has the highest. gain[p] times it is the pulse amplitude.
func (pr *preamble) fit(m []uint16, j, p int, silence float32) float32 {
	x := (*[gateSpan]uint16)(m[j : j+gateSpan])
	t := &pr.taps[p]
	sum := t[0].w0*int32(x[0]) + t[0].w1*int32(x[1])
	for i := 1; i < 4; i++ {
		k := t[i].at & 15
		sum += t[i].w0*int32(x[k]) + t[i].w1*int32(x[k+1])
	}
	return (float32(sum) - 4*halfBit*silence) * pr.norm[p]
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
