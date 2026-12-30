// Ported from SatWebReceiver crates/swr-dsp/src/fft/window.rs (relicensed under Apache-2.0 by its author).

package dsp

import "math"

// Window is an analysis window of the spectrum FFT. Windows are periodic
// (DFT-even): w[n] is evaluated at n/N, so a bin-centred tone leaks nothing
// with the rectangular window and the cosine-sum coefficients sum to N·a0.
type Window uint8

const (
	// WindowRectangular has no weighting (−13 dB side lobes).
	WindowRectangular Window = iota
	// WindowHann is the raised cosine (−31 dB side lobes).
	WindowHann
	// WindowBlackmanHarris is the 4-term Blackman-Harris (−92 dB side lobes;
	// F. J. Harris, Proc. IEEE 66(1), 1978).
	WindowBlackmanHarris
)

// String returns the stable snake_case identifier.
func (w Window) String() string {
	switch w {
	case WindowHann:
		return "hann"
	case WindowBlackmanHarris:
		return "blackman_harris"
	}
	return "rectangular"
}

// ParseWindow returns the window of a stable identifier.
func ParseWindow(s string) (Window, bool) {
	for _, w := range []Window{WindowRectangular, WindowHann, WindowBlackmanHarris} {
		if w.String() == s {
			return w, true
		}
	}
	return 0, false
}

func (w Window) terms() [4]float64 {
	switch w {
	case WindowHann:
		return [4]float64{0.5, 0.5, 0, 0}
	case WindowBlackmanHarris:
		return [4]float64{0.35875, 0.48829, 0.14128, 0.01168}
	}
	return [4]float64{1, 0, 0, 0}
}

// CoherentGain returns the mean of the coefficients.
func (w Window) CoherentGain() float64 { return w.terms()[0] }

// ENBW returns the equivalent noise bandwidth in bins, N·Σw²/(Σw)².
func (w Window) ENBW() float64 {
	t := w.terms()
	return (t[0]*t[0] + (t[1]*t[1]+t[2]*t[2]+t[3]*t[3])/2) / (t[0] * t[0])
}

// Coefficients returns the n periodic window coefficients.
func (w Window) Coefficients(n int) []float32 {
	t := w.terms()
	out := make([]float32, n)
	for i := range out {
		x := 2 * math.Pi * float64(i) / float64(n)
		out[i] = float32(t[0] - t[1]*math.Cos(x) + t[2]*math.Cos(2*x) - t[3]*math.Cos(3*x))
	}
	return out
}

// Midpoint returns the window evaluated in the middle of each of n samples, at
// (n+1/2)/N: symmetric and without zeros at the ends, which is what the taps of
// a filter and the shape of a symbol need. An analysis FFT wants Coefficients.
func (w Window) Midpoint(n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = w.at((float64(i) + 0.5) / float64(n))
	}
	return out
}

// at evaluates the window at a position from 0 to 1.
func (w Window) at(position float64) float64 {
	t := w.terms()
	x := 2 * math.Pi * position
	return t[0] - t[1]*math.Cos(x) + t[2]*math.Cos(2*x) - t[3]*math.Cos(3*x)
}
