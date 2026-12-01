// Ported from SatWebReceiver crates/swr-dsp/src/convert.rs (relicensed under Apache-2.0 by its author).

package dsp

import (
	"encoding/binary"
	"math"

	"git.jonis.com.br/jmaurin/fd-sdr/driver"
	"git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"
)

// CU8Value returns the float value of one offset-binary component
// (x/127.5 − 1, from a 256-entry table).
func CU8Value(b byte) float32 { return simd.CU8Value(b) }

// ConvertCU8 converts interleaved unsigned 8-bit I,Q (RTL-SDR) into dst and
// returns the number of complex samples written: min(len(dst), len(src)/2).
// The vector kernel (simd.CU8) equals the table bit for bit.
func ConvertCU8(dst []complex64, src []byte) int {
	n := min(len(dst), len(src)/2)
	simd.CU8(dst[:n], src[:2*n])
	return n
}

// ConvertCS16 converts interleaved little-endian signed 16-bit I,Q into dst
// (x/32768) and returns the number of complex samples written.
func ConvertCS16(dst []complex64, src []byte) int {
	n := min(len(dst), len(src)/4)
	simd.CS16(dst[:n], src[:4*n])
	return n
}

// ConvertCF32 copies interleaved little-endian float32 I,Q into dst and
// returns the number of complex samples written.
func ConvertCF32(dst []complex64, src []byte) int {
	n := min(len(dst), len(src)/8)
	src = src[:8*n]
	dst = dst[:n]
	for i := range dst {
		re := math.Float32frombits(binary.LittleEndian.Uint32(src[8*i:]))
		im := math.Float32frombits(binary.LittleEndian.Uint32(src[8*i+4:]))
		dst[i] = complex(re, im)
	}
	return n
}

// Convert converts samples of format f into dst; it returns 0 for an unknown
// format.
func Convert(dst []complex64, f driver.Format, src []byte) int {
	switch f {
	case driver.FormatCU8:
		return ConvertCU8(dst, src)
	case driver.FormatCS16:
		return ConvertCS16(dst, src)
	case driver.FormatCF32:
		return ConvertCF32(dst, src)
	}
	return 0
}
