package voice

import (
	"fmt"
	"math"

	"github.com/jmceara/fd-sdr/dsp"
	"github.com/jmceara/fd-sdr/dsp/simd"
)

// Notch removes one frequency of the audio. It is the notch of R. Bristow-Johnson, "Cookbook
// formulae for audio EQ biquad filter coefficients" (W3C Audio EQ Cookbook).
type Notch struct {
	rate       float64
	b0, b1, a2 float64 // b2 = b0 and a1 = b1
	s1, s2     float64
}

// NewNotch returns a notch at a frequency, in Hz. The width is between the points 3 dB down.
func NewNotch(rate int, frequency, width float64) (*Notch, error) {
	n := &Notch{rate: float64(rate)}
	return n, n.Set(frequency, width)
}

// Set moves the notch while it runs. The frequencies are in Hz.
func (n *Notch) Set(frequency, width float64) error {
	if !(frequency > 0 && frequency < n.rate/2 && width > 0 && width < n.rate/2) {
		return fmt.Errorf("%w: notch at %v Hz, %v Hz wide", dsp.ErrInvalidParameter, frequency, width)
	}
	// The bandwidth of the digital filter is exact with tan(w/2) in place of sin(w0)/2Q.
	alpha := math.Tan(math.Pi * width / n.rate)
	n.b0 = 1 / (1 + alpha)
	n.b1 = -2 * math.Cos(2*math.Pi*frequency/n.rate) * n.b0
	n.a2 = (1 - alpha) * n.b0
	return nil
}

// Process filters the samples in place.
func (n *Notch) Process(samples []float32) {
	for i, sample := range samples {
		x := float64(clean(sample))
		y := n.b0*x + n.s1
		n.s1 = n.b1*x - n.b1*y + n.s2
		n.s2 = n.b0*x - n.a2*y
		samples[i] = float32(y)
	}
}

const (
	autoNotchSpan  = 0.004 // seconds of audio used to predict
	autoNotchGap   = 0.002 // seconds between that audio and the predicted sample
	autoNotchAdapt = 0.15  // seconds to learn a tone; slower than speech changes
	autoNotchLeak  = 0.003 // part of a tone left on purpose, so that old tones are forgotten
)

// AutoNotch removes steady tones wherever they are, such as carriers over an SSB signal. It
// would also remove CW and data signals: use it only with voice.
//
// It is the adaptive line enhancer of B. Widrow et al., "Adaptive noise cancelling: principles
// and applications", Proc. IEEE 63(12), 1975, with a normalized step: what can be predicted
// from audio a little older is a tone, and only the rest goes on.
type AutoNotch struct {
	weights  []float32
	line     []float32 // past audio, then the piece being processed
	past     int
	mu, keep float32
}

// NewAutoNotch returns an automatic notch.
func NewAutoNotch(rate int) (*AutoNotch, error) {
	if rate < minRate || rate > maxRate {
		return nil, fmt.Errorf("%w: a rate of %d Hz", dsp.ErrInvalidParameter, rate)
	}
	taps, gap := int(autoNotchSpan*float64(rate)), int(autoNotchGap*float64(rate))
	// A tone excites two modes of the filter, each with half of the power.
	mu := 2 / (autoNotchAdapt * float64(rate))
	return &AutoNotch{
		weights: make([]float32, taps),
		past:    taps + gap - 1,
		line:    make([]float32, taps+gap-1+piece),
		mu:      float32(mu),
		keep:    float32(1 - autoNotchLeak*mu/2),
	}, nil
}

// Reset forgets the tones.
func (a *AutoNotch) Reset() {
	clear(a.weights)
	clear(a.line)
}

// Process filters the samples in place.
func (a *AutoNotch) Process(samples []float32) {
	for at := 0; at < len(samples); at += piece {
		a.process(samples[at:min(at+piece, len(samples))])
	}
}

func (a *AutoNotch) process(samples []float32) {
	for i, x := range samples {
		a.line[a.past+i] = clean(x)
	}
	w := a.weights
	for i := range samples {
		u := a.line[i : i+len(w)]
		e := a.line[a.past+i] - simd.DotRR(w, u)
		step := a.mu * e / (simd.DotRR(u, u) + 1e-12)
		for k, v := range u {
			w[k] = w[k]*a.keep + step*v
		}
		samples[i] = e
	}
	copy(a.line, a.line[len(samples):len(samples)+a.past])
}
