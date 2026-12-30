// Package voice cleans demodulated voice, for any receiver: a notch at one
// frequency, an automatic notch that follows steady tones, and noise reduction.
//
// The samples are real audio with full scale 1.0, at 8000 to 48000 samples per
// second. Every Process works in place, allocates nothing and takes blocks of
// any size. A sample that is not a number, or far beyond full scale, counts as
// silence: one of them would stay forever in a filter with feedback. A value
// serves one stream.
package voice

const (
	piece = 1024 // samples in a pass; the buffers have this size

	minRate, maxRate = 8000, 48000
)

// clean replaces what no receiver delivers.
func clean(x float32) float32 {
	if x >= -1000 && x <= 1000 {
		return x
	}
	return 0
}
