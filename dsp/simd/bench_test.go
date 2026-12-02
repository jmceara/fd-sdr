package simd

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

// Per-kernel benchmarks for every implementation of this CPU
// (BenchmarkX/<size>/<impl>).

func benchImpls(b *testing.B, name string, fn func(b *testing.B)) {
	prev := Impl()
	b.Cleanup(func() { SetImpl(prev) })
	for _, impl := range Impls() {
		SetImpl(impl)
		b.Run(name+"/"+impl, fn)
	}
}

func benchVec(n int) []complex64 {
	x := make([]complex64, n)
	randC(rand.New(rand.NewPCG(uint64(n), 1)), x, 1)
	return x
}

func BenchmarkMul(b *testing.B) {
	for _, n := range []int{128, 16384} {
		x, y, dst := benchVec(n), benchVec(n + 1)[1:], make([]complex64, n)
		benchImpls(b, fmt.Sprint(n), func(b *testing.B) {
			b.SetBytes(int64(n) * 8)
			for b.Loop() {
				Mul(dst, x, y)
			}
		})
	}
}

// BenchmarkRadix4Pass: one pass over 16384 samples (the channelizer FFT) at
// the strides of its passes; s=1 is the first pass.
func BenchmarkRadix4Pass(b *testing.B) {
	const n = 16384
	const l = n / 4
	x, y := benchVec(n), make([]complex64, n)
	tw := benchVec(3 * l)
	for _, s := range []int{1, 4, 64, 1024} {
		benchImpls(b, fmt.Sprint("s=", s), func(b *testing.B) {
			b.SetBytes(n * 8)
			for b.Loop() {
				if s == 1 {
					Radix4FirstPass(y, x[:l], x[l:2*l], x[2*l:3*l], x[3*l:], tw[:l], tw[l:2*l], tw[2*l:])
				} else {
					Radix4Pass(y, x[:l], x[l:2*l], x[2*l:3*l], x[3*l:], s, tw)
				}
			}
		})
	}
}

// BenchmarkSplitPass: the split layout passes over 16384 samples; "first" and
// "last" are the passes that enter and leave the layout, gap is the padding
// between the eight parts of a radix-8 input (0: a power of two apart).
func BenchmarkSplitPass(b *testing.B) {
	const n = 16384
	const l = n / 4
	x, y := benchVec(n+7*8), make([]complex64, n)
	tw := benchVec(7 * n / 8)
	run := func(name string, fn func()) {
		benchImpls(b, name, func(b *testing.B) {
			b.SetBytes(n * 8)
			for b.Loop() {
				fn()
			}
		})
	}
	a, bb, c, d := x[:l], x[l:2*l], x[2*l:3*l], x[3*l:4*l]
	run("r4first", func() { Radix4FirstPassSplit(y, a, bb, c, d, tw[:3*l]) })
	run("r4/s=4", func() { Radix4PassSplit(y, a, bb, c, d, 4, tw[:3*l/4]) })
	run("r4last", func() { Radix4LastPassSplit(y, a, bb, c, d) })
	for _, gap := range []int{0, 8} {
		for _, s := range []int{4, 256} {
			run(fmt.Sprint("r8/s=", s, "/gap=", gap), func() {
				Radix8PassSplit(y, x, n/8+gap, s, tw[:7*n/8/s], false)
			})
		}
		run(fmt.Sprint("r8last/gap=", gap), func() { Radix8LastPassSplit(y, x, n/8+gap, false) })
	}
}

func BenchmarkPower(b *testing.B) {
	const n = 8192
	x, p := benchVec(n), make([]float32, n)
	benchImpls(b, fmt.Sprint(n), func(b *testing.B) {
		b.SetBytes(n * 8)
		for b.Loop() {
			Power(p, x, 0.5)
		}
	})
}

func BenchmarkMagnitude(b *testing.B) {
	const n = 8192
	x, p := benchVec(n), make([]float32, n)
	benchImpls(b, fmt.Sprint(n), func(b *testing.B) {
		b.SetBytes(n * 8)
		for b.Loop() {
			Magnitude(p, x)
		}
	})
}

// BenchmarkDotRC: 64 taps, 1143 (mixer+FIR channel filter at 2.048 MS/s) and
// 2285 (the channelizer's default filter length).
func BenchmarkDotRC(b *testing.B) {
	for _, n := range []int{64, 1143, 2285} {
		x := benchVec(n)
		taps := make([]float32, n)
		for i := range taps {
			taps[i] = real(x[(i*7)%n])
		}
		var sink complex64
		benchImpls(b, fmt.Sprint(n), func(b *testing.B) {
			for b.Loop() {
				sink += DotRC(taps, x)
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(n), "ns/tap")
		})
		_ = sink
	}
}

func BenchmarkCU8(b *testing.B) {
	const n = 16384
	src, dst := make([]byte, 2*n), make([]complex64, n)
	for i := range src {
		src[i] = byte(i * 37)
	}
	benchImpls(b, fmt.Sprint(n), func(b *testing.B) {
		b.SetBytes(2 * n)
		for b.Loop() {
			CU8(dst, src)
		}
	})
}

func BenchmarkCS16(b *testing.B) {
	const n = 16384
	src, dst := make([]byte, 4*n), make([]complex64, n)
	for i := range src {
		src[i] = byte(i * 37)
	}
	benchImpls(b, fmt.Sprint(n), func(b *testing.B) {
		b.SetBytes(4 * n)
		for b.Loop() {
			CS16(dst, src)
		}
	})
}
