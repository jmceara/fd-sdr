// Ported from SatWebReceiver crates/swr-dsp/src/dc/mod.rs (relicensed under Apache-2.0 by its author).

package dsp

import (
	"errors"
	"math"
)

// ErrInvalidParameter is returned by constructors given a value outside its range.
var ErrInvalidParameter = errors.New("dsp: invalid parameter")

// DCBlocker removes the DC offset of I and Q with a single-pole running mean
// m[n] = m[n−1] + α·(x[n] − m[n−1]), y[n] = x[n] − m[n], α = 1 − e^(−1/(τ·fs)).
// Its transfer function is H(z) = r(1 − z⁻¹)/(1 − r·z⁻¹) with r = 1 − α.
// The mean is kept in float64, so long runs neither drift nor accumulate
// rounding noise; the first sample after Reset seeds the mean (no start step).
type DCBlocker struct {
	sampleRate float64
	tau        float64
	alpha      float64
	meanI      float64
	meanQ      float64
	primed     bool
}

// NewDCBlocker returns a blocker with time constant tau seconds at sampleRate
// samples/s. tau·sampleRate must be at least 1.
func NewDCBlocker(sampleRate, tau float64) (*DCBlocker, error) {
	if !(sampleRate > 0) || math.IsInf(sampleRate, 0) {
		return nil, ErrInvalidParameter
	}
	d := &DCBlocker{sampleRate: sampleRate}
	if err := d.SetTimeConstant(tau); err != nil {
		return nil, err
	}
	return d, nil
}

// SetTimeConstant changes τ keeping the state.
func (d *DCBlocker) SetTimeConstant(tau float64) error {
	if math.IsNaN(tau) || math.IsInf(tau, 0) || tau*d.sampleRate < 1 {
		return ErrInvalidParameter
	}
	d.tau = tau
	d.alpha = 1 - math.Exp(-1/(tau*d.sampleRate))
	return nil
}

// Alpha returns the smoothing factor of the running mean.
func (d *DCBlocker) Alpha() float64 { return d.alpha }

// DC returns the current estimate of the I and Q offsets.
func (d *DCBlocker) DC() (i, q float64) { return d.meanI, d.meanQ }

// ResponseMagnitude returns |H| at frequencyHz (exact, from the transfer function).
func (d *DCBlocker) ResponseMagnitude(frequencyHz float64) float64 {
	w := 2 * math.Pi * frequencyHz / d.sampleRate
	r := 1 - d.alpha
	num := r * r * (2 - 2*math.Cos(w))
	den := 1 + r*r - 2*r*math.Cos(w)
	return math.Sqrt(num / den)
}

// Reset forgets the state; the next sample re-seeds the mean.
func (d *DCBlocker) Reset() { d.meanI, d.meanQ, d.primed = 0, 0, false }

// Process writes the blocked samples of src into dst (dst may alias src) and
// returns min(len(dst), len(src)).
func (d *DCBlocker) Process(dst, src []complex64) int {
	n := min(len(dst), len(src))
	if n == 0 {
		return 0
	}
	mi, mq, a := d.meanI, d.meanQ, d.alpha
	if !d.primed {
		mi, mq = float64(real(src[0])), float64(imag(src[0]))
		d.primed = true
	}
	for k, x := range src[:n] {
		xi, xq := float64(real(x)), float64(imag(x))
		mi += a * (xi - mi)
		mq += a * (xq - mq)
		dst[k] = complex(float32(xi-mi), float32(xq-mq))
	}
	d.meanI, d.meanQ = mi, mq
	return n
}
