// Ported from SatWebReceiver crates/swr-dsp/src/spectrum/frame.rs (relicensed under Apache-2.0 by its author).

package spectrum

import "math"

const (
	// FloorDB is the dBFS of quantised value 0 and the lowest level a frame shows.
	FloorDB = -120.0
	// StepDB is the size of one quantisation step in dB (0 dBFS = 240, top 255 = +7.5 dBFS).
	StepDB = 0.5
)

// QuantizeDB maps a level in dBFS to u8 = round((dB + 120)/0.5), clamped to
// 0..255; NaN reads 0.
func QuantizeDB(dbfs float32) uint8 {
	v := math.Round(float64((dbfs - FloorDB) / StepDB))
	if !(v > 0) { // also NaN
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// DequantizeDB returns the level in dBFS a quantised value stands for.
func DequantizeDB(v uint8) float32 { return FloorDB + float32(v)*StepDB }

// Quantize quantises dbfs into dst element by element (the shorter decides).
func Quantize(dst []uint8, dbfs []float32) {
	n := min(len(dst), len(dbfs))
	for i, v := range dbfs[:n] {
		dst[i] = QuantizeDB(v)
	}
}

// ReduceMax reduces src to len(dst) bins taking the maximum of each group:
// output bin j covers source bins ⌊j·N/W⌋..⌊(j+1)·N/W⌋, so a narrow carrier
// never disappears on a narrow display. A dst as long as src is a copy; a
// longer or empty dst is left untouched.
func ReduceMax(dst, src []uint8) {
	n, w := len(src), len(dst)
	if w == 0 || w > n {
		return
	}
	if w == n {
		copy(dst, src)
		return
	}
	for j := range dst {
		start, end := j*n/w, (j+1)*n/w
		m := src[start]
		for _, v := range src[start+1 : end] {
			m = max(m, v)
		}
		dst[j] = m
	}
}

// NoiseFloor returns the median of levels (dBFS), a statistic a minority of
// carriers does not move. scratch must be at least as long as levels; it is
// overwritten. An empty spectrum reads −Inf. Allocates nothing.
//
// For noise only, the median of one unaveraged spectrum sits about 1.6 dB
// under the mean power (bin power is exponentially distributed); averaging
// shrinks the bias (≈ 0.2 dB at 8 spectra).
func NoiseFloor(levels, scratch []float32) float32 {
	n := len(levels)
	if n == 0 || len(scratch) < n {
		return float32(math.Inf(-1))
	}
	s := scratch[:n]
	copy(s, levels)
	return nthElement(s, n/2)
}

// nthElement returns the k-th smallest value of s, reordering s
// (Hoare partition, median-of-three pivot; no allocation).
func nthElement(s []float32, k int) float32 {
	lo, hi := 0, len(s)-1
	for lo < hi {
		mid := lo + (hi-lo)/2
		if s[mid] < s[lo] {
			s[mid], s[lo] = s[lo], s[mid]
		}
		if s[hi] < s[lo] {
			s[hi], s[lo] = s[lo], s[hi]
		}
		if s[hi] < s[mid] {
			s[hi], s[mid] = s[mid], s[hi]
		}
		pivot := s[mid]
		i, j := lo, hi
		for i <= j {
			for s[i] < pivot {
				i++
			}
			for pivot < s[j] {
				j--
			}
			if i <= j {
				s[i], s[j] = s[j], s[i]
				i++
				j--
			}
		}
		switch {
		case k <= j:
			hi = j
		case k >= i:
			lo = i
		default:
			return s[k]
		}
	}
	return s[k]
}
