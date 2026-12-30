package dsp

import "math"

// Discriminator is the FM quadrature detector: y[n] = arg(x[n]·x*[n−1]),
// scaled so that the peak deviation reads ±1. The amplitude of the input does
// not matter, but noise does: filter the channel first. Like Envelope, it is
// shared by every receiver built on this library.
type Discriminator struct {
	scale    float64 // from radians per sample to full scale
	previous complex64
}

// NewDiscriminator returns a detector at sampleRate samples/s; deviationHz is
// the peak deviation, below half the sample rate.
func NewDiscriminator(sampleRate, deviationHz float64) (*Discriminator, error) {
	if !(sampleRate > 0) || math.IsInf(sampleRate, 0) || !(deviationHz > 0) || deviationHz >= sampleRate/2 {
		return nil, ErrInvalidParameter
	}
	return &Discriminator{scale: sampleRate / (2 * math.Pi * deviationHz)}, nil
}

// Reset forgets the last sample.
func (d *Discriminator) Reset() { d.previous = 0 }

// Process demodulates src into dst and returns min(len(dst), len(src)). A
// constant frequency error of the receiver comes out as DC.
func (d *Discriminator) Process(dst []float32, src []complex64) int {
	n := min(len(dst), len(src))
	p := d.previous
	for i, v := range src[:n] {
		re := float64(real(v))*float64(real(p)) + float64(imag(v))*float64(imag(p))
		im := float64(imag(v))*float64(real(p)) - float64(real(v))*float64(imag(p))
		dst[i] = float32(math.Atan2(im, re) * d.scale)
		p = v
	}
	d.previous = p
	return n
}
