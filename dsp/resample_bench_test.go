package dsp

import "testing"

// BenchmarkRational2to1 is the airband audio resampler (16 kHz envelope to
// 8 kHz audio, real samples carried as complex) on blocks of 320 inputs;
// %core is the share of one core for one channel.
func BenchmarkRational2to1(b *testing.B) {
	r, err := NewRational(1, 2, DefaultResamplerSpec)
	if err != nil {
		b.Fatal(err)
	}
	x := make([]complex64, 320)
	for i := range x {
		x[i] = complex(float32(i%17)*0.01, 0)
	}
	out := make([]complex64, 200)
	for b.Loop() {
		r.Process(out, x)
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)*50/1e7, "%core")
	b.ReportMetric(float64(r.TapsPerBranch()), "taps")
}

// BenchmarkRational2to1Real is BenchmarkRational2to1 on real samples
// (Rational.ProcessReal).
func BenchmarkRational2to1Real(b *testing.B) {
	r, err := NewRational(1, 2, DefaultResamplerSpec)
	if err != nil {
		b.Fatal(err)
	}
	x := make([]float32, 320)
	for i := range x {
		x[i] = float32(i%17) * 0.01
	}
	out := make([]float32, 200)
	for b.Loop() {
		r.ProcessReal(out, x)
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)*50/1e7, "%core")
}
