package dsp

import "github.com/jmceara/fd-sdr/dsp/simd"

// Envelope is the AM envelope detector: y = |x| (exact square root, SIMD).
// The output carries the carrier as DC; the caller removes it (see DCBlocker)
// when it needs audio. It is shared by every receiver built on this library
// (voice AM, ACARS and any other amplitude-modulated channel).
type Envelope struct{}

// Process writes |src[i]| into dst and returns min(len(dst), len(src)).
func (Envelope) Process(dst []float32, src []complex64) int {
	n := min(len(dst), len(src))
	simd.Magnitude(dst[:n], src[:n])
	return n
}

// Reset is a no-op (the detector has no state).
func (Envelope) Reset() {}
