// Ported from SatWebReceiver crates/swr-dsp/src/filter/design.rs (relicensed under Apache-2.0 by its author).

package dsp

import "math"

// MaxTaps is the longest filter the design functions produce.
const MaxTaps = 4095

// maxPrototypeTaps bounds the prototype of a polyphase bank (each branch is
// then at most MaxTaps long).
const maxPrototypeTaps = 65535

// DesignMarginDB is added to the requested attenuation when sizing and shaping
// a Kaiser design: Kaiser's formulas are approximate, designing for A + 2 dB
// makes both bands meet the specification.
const DesignMarginDB = 2.0

// besselI0 is the zeroth-order modified Bessel function of the first kind
// (power series, converges for every x).
func besselI0(x float64) float64 {
	half := x / 2
	term, sum := 1.0, 1.0
	for k := 1; k < 200; k++ {
		f := half / float64(k)
		term *= f * f
		sum += term
		if term < sum*1e-17 {
			break
		}
	}
	return sum
}

// KaiserBeta returns Kaiser's β for a stopband attenuation in dB.
func KaiserBeta(attenuationDB float64) float64 {
	switch {
	case attenuationDB > 50:
		return 0.1102 * (attenuationDB - 8.7)
	case attenuationDB >= 21:
		return 0.5842*math.Pow(attenuationDB-21, 0.4) + 0.07886*(attenuationDB-21)
	}
	return 0
}

// KaiserTaps returns the odd number of taps for an attenuation and a
// transition width given as a fraction of the sample rate (Kaiser's estimate
// (A − 7.95)/(14.36·Δf) + 1, rounded up to odd).
func KaiserTaps(attenuationDB, transition float64) int {
	est := math.Ceil((attenuationDB-7.95)/(14.36*transition)) + 1
	n := int(max(est, 3))
	return n | 1
}

// KaiserWindow returns the n-point (symmetric) Kaiser window.
func KaiserWindow(n int, beta float64) []float64 {
	w := make([]float64, n)
	if n == 1 {
		w[0] = 1
		return w
	}
	m := float64(n - 1)
	den := besselI0(beta)
	for i := range w {
		r := 2*float64(i)/m - 1
		w[i] = besselI0(beta*math.Sqrt(max(1-r*r, 0))) / den
	}
	return w
}

// LowpassSpec specifies a low-pass filter: flat up to PassbandHz, down by
// AttenuationDB at PassbandHz + TransitionHz.
type LowpassSpec struct {
	SampleRate    float64
	PassbandHz    float64
	TransitionHz  float64
	AttenuationDB float64 // 21 to 150
}

func (s LowpassSpec) taps(maxTaps int) (int, error) {
	ok := s.SampleRate > 0 && !math.IsInf(s.SampleRate, 0) &&
		s.AttenuationDB >= 21 && s.AttenuationDB <= 150 &&
		s.TransitionHz > 0 && !math.IsInf(s.TransitionHz, 0) &&
		s.PassbandHz >= 0 && s.PassbandHz+s.TransitionHz <= s.SampleRate/2
	if !ok {
		return 0, ErrInvalidParameter
	}
	n := KaiserTaps(s.AttenuationDB+DesignMarginDB, s.TransitionHz/s.SampleRate)
	if n > maxTaps {
		return 0, ErrInvalidParameter
	}
	return n, nil
}

// lowpassPrototype designs the Kaiser-windowed sinc in float64 with unit DC gain.
func lowpassPrototype(s LowpassSpec, maxTaps int) ([]float64, error) {
	n, err := s.taps(maxTaps)
	if err != nil {
		return nil, err
	}
	cutoff := (s.PassbandHz + s.TransitionHz/2) / s.SampleRate // cycles/sample
	w := KaiserWindow(n, KaiserBeta(s.AttenuationDB+DesignMarginDB))
	centre := float64(n-1) / 2
	var sum float64
	for i := range w {
		t := float64(i) - centre
		sinc := 2 * cutoff
		if t != 0 {
			sinc = math.Sin(2*math.Pi*cutoff*t) / (math.Pi * t)
		}
		w[i] *= sinc
		sum += w[i]
	}
	for i := range w {
		w[i] /= sum
	}
	return w, nil
}

// Lowpass designs a linear-phase (odd length, symmetric) real low-pass with
// unit DC gain; group delay (len−1)/2.
func Lowpass(s LowpassSpec) ([]float32, error) {
	p, err := lowpassPrototype(s, MaxTaps)
	if err != nil {
		return nil, err
	}
	out := make([]float32, len(p))
	for i, v := range p {
		out[i] = float32(v)
	}
	return out, nil
}

// ResponseDB returns the magnitude response in dB of real taps at f cycles per
// sample (float64 DTFT). Used by tests and by the channelizer design.
func ResponseDB(taps []float32, f float64) float64 {
	var re, im float64
	for n, h := range taps {
		s, c := math.Sincos(-2 * math.Pi * f * float64(n))
		re += float64(h) * c
		im += float64(h) * s
	}
	return 10 * math.Log10(max(re*re+im*im, 1e-30))
}
