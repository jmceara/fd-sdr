package dsp

import "testing"

// BenchmarkIQCorrectorChunk: the 2048-sample chunks of a live receiver
// (first-level cache resident), correcting and measuring only.
func BenchmarkIQCorrectorChunk(b *testing.B) {
	for _, on := range []bool{true, false} {
		name := "enabled"
		if !on {
			name = "disabled"
		}
		b.Run(name, func(b *testing.B) {
			c, _ := NewIQCorrector(2.048e6, 0.05, 0.5)
			c.SetEnabled(on)
			x := noise(2048, 8)
			c.Process(x, x)
			b.SetBytes(int64(len(x)) * 8)
			b.ResetTimer()
			for b.Loop() {
				c.Process(x, x)
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(len(x)), "ns/sample")
		})
	}
}
