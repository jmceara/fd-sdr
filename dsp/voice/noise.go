package voice

import (
	"fmt"
	"math"

	"github.com/jmceara/fd-sdr/dsp"
	"github.com/jmceara/fd-sdr/dsp/fft"
)

const (
	noiseFrame = 0.020 // seconds, rounded up to a power of two samples

	// Noise estimation, from the paper cited in NoiseReducer.
	presenceSNR    = 31.6227766 // 15 dB
	noiseSmooth    = 0.8
	presenceSmooth = 0.9
	presenceCap    = 0.99

	priorSmooth = 0.98 // Ephraim and Malah
	seedFrames  = 6    // the first frames are taken as noise
	minPower    = 1e-20
)

// NoiseReducer lowers the steady noise under a voice. It estimates the noise of each frequency
// with T. Gerkmann and R. Hendriks, "Unbiased MMSE-based noise power estimation with low
// complexity and low tracking delay", IEEE Trans. Audio, Speech, and Language Processing 20(4),
// 2012, and reduces it with the estimator of Y. Ephraim and D. Malah, "Speech enhancement using a
// minimum mean-square error log-spectral amplitude estimator", IEEE Trans. ASSP 33(2), 1985.
//
// A steady tone is noise to it: do not use it with CW and data.
type NoiseReducer struct {
	plan     *fft.RealPlan
	size     int
	window   []float32
	in       []float32 // the last frame
	out      []float32 // the sum of the overlapped frames
	frame    []float32
	spectrum []complex64
	at       int // samples into the current half frame
	frames   int

	noise    []float64
	presence []float64
	clean    []float64 // power of the last frame after reduction, in units of the noise
	floor    float64
}

// NewNoiseReducer returns a noise reducer that lowers noise by at most depth, in dB: 6 to 30.
// Around 12 keeps the voice natural.
func NewNoiseReducer(rate int, depth float64) (*NoiseReducer, error) {
	if rate < minRate || rate > maxRate {
		return nil, fmt.Errorf("%w: a rate of %d Hz", dsp.ErrInvalidParameter, rate)
	}
	size := 1
	for float64(size) < noiseFrame*float64(rate) {
		size *= 2
	}
	plan, err := fft.NewRealPlan(size)
	if err != nil {
		return nil, err
	}
	n := &NoiseReducer{
		plan: plan, size: size, window: dsp.WindowHann.Coefficients(size),
		in: make([]float32, size), out: make([]float32, size), frame: make([]float32, size),
		spectrum: make([]complex64, size/2+1),
		noise:    make([]float64, size/2+1), presence: make([]float64, size/2+1), clean: make([]float64, size/2+1),
	}
	for i, w := range n.window {
		n.window[i] = float32(math.Sqrt(float64(w))) // applied twice, before and after
	}
	return n, n.SetDepth(depth)
}

// SetDepth changes how much the noise is lowered, while it runs.
func (n *NoiseReducer) SetDepth(depth float64) error {
	if !(depth >= 6 && depth <= 30) {
		return fmt.Errorf("%w: noise reduction of %v dB", dsp.ErrInvalidParameter, depth)
	}
	n.floor = math.Pow(10, -depth/20)
	return nil
}

// Delay is how many samples later the audio comes out.
func (n *NoiseReducer) Delay() int { return n.size }

// Reset forgets the audio and the noise.
func (n *NoiseReducer) Reset() {
	clear(n.in)
	clear(n.out)
	clear(n.noise)
	clear(n.presence)
	clear(n.clean)
	n.at, n.frames = 0, 0
}

// Process reduces the noise in place.
func (n *NoiseReducer) Process(samples []float32) {
	half := n.size / 2
	for len(samples) > 0 {
		part := samples[:min(len(samples), half-n.at)]
		for i, x := range part {
			n.in[half+n.at+i] = clean(x)
			part[i] = n.out[n.at+i]
		}
		n.at += len(part)
		samples = samples[len(part):]
		if n.at == half {
			n.reduce()
			n.at = 0
		}
	}
}

// reduce processes the last frame, once every half frame.
func (n *NoiseReducer) reduce() {
	half := n.size / 2
	for i, w := range n.window {
		n.frame[i] = n.in[i] * w
	}
	n.plan.Forward(n.spectrum, n.frame)
	total := 0.0
	for k, x := range n.spectrum {
		re, im := float64(real(x)), float64(imag(x))
		total += re*re + im*im
		g := float32(n.gain(k, re*re+im*im))
		n.spectrum[k] = complex(real(x)*g, imag(x)*g)
	}
	if total > float64(n.size)*minPower { // the filters before this start with silence
		n.frames = min(n.frames+1, seedFrames)
	}
	n.plan.Inverse(n.frame, n.spectrum)
	scale := 1 / float32(n.size) // of the transform
	copy(n.out, n.out[half:])
	clear(n.out[half:])
	for i, w := range n.window {
		n.out[i] += n.frame[i] * w * scale
	}
	copy(n.in, n.in[half:])
}

// gain updates the noise of a frequency and returns what to multiply it by.
func (n *NoiseReducer) gain(k int, power float64) float64 {
	power = max(power, minPower)
	if n.frames < seedFrames {
		n.noise[k] += (power - n.noise[k]) / float64(n.frames+1)
		return n.floor
	}
	noise := n.noise[k]
	voice := 1 / (1 + (1+presenceSNR)*math.Exp(-power/noise*presenceSNR/(1+presenceSNR)))
	n.presence[k] = presenceSmooth*n.presence[k] + (1-presenceSmooth)*voice
	if n.presence[k] > presenceCap { // otherwise a louder noise could pass for voice forever
		voice = min(voice, presenceCap)
	}
	noise = noiseSmooth*noise + (1-noiseSmooth)*(voice*noise+(1-voice)*power)
	noise = max(noise, minPower)
	n.noise[k] = noise

	posterior := min(power/noise, 1e6)
	prior := max(priorSmooth*n.clean[k]+(1-priorSmooth)*max(posterior-1, 0), 1e-3)
	wiener := prior / (1 + prior)
	g := min(wiener*halfExpE1(wiener*posterior), 1)
	n.clean[k] = g * g * posterior
	return max(g, n.floor)
}

// halfExpE1 is exp(E1(x)/2), where E1 is the exponential integral, by the approximations 5.1.53
// and 5.1.56 of M. Abramowitz and I. Stegun, Handbook of Mathematical Functions.
func halfExpE1(x float64) float64 {
	if x <= 1 {
		x = max(x, 1e-12)
		p := -0.57721566 + x*(0.99999193+x*(-0.24991055+x*(0.05519968+x*(-0.00976004+x*0.00107857))))
		return math.Exp(p/2) / math.Sqrt(x)
	}
	a := 0.2677737343 + x*(8.6347608925+x*(18.0590169730+x*(8.5733287401+x)))
	b := 3.9584969228 + x*(21.0996530827+x*(25.6329561486+x*(9.5733223454+x)))
	return math.Exp(math.Exp(-x) / x * a / b / 2)
}
