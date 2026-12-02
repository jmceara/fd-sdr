package fft

import (
	"fmt"
	"testing"

	"git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"
	"gonum.org/v1/gonum/dsp/fourier"
)

// Benchmarks against gonum (complex128, test-only reference).

var benchSizes = []int{1024, 4096, 8192, 16384}

// forImpls runs fn once per kernel implementation of this CPU (generic =
// the scalar "before", sse2/avx2/neon = "after").
func forImpls(b *testing.B, name string, fn func(b *testing.B)) {
	prev := simd.Impl()
	defer simd.SetImpl(prev)
	for _, impl := range simd.Impls() {
		simd.SetImpl(impl)
		b.Run(name+impl, fn)
	}
}

func BenchmarkForward(b *testing.B) {
	for _, n := range benchSizes {
		p, _ := NewPlan(n)
		x := randVec(n, 1)
		y := make([]complex64, n)
		forImpls(b, fmt.Sprint(n, "/"), func(b *testing.B) {
			b.SetBytes(int64(n) * 8)
			for b.Loop() {
				p.Forward(y, x)
			}
		})
	}
}

// BenchmarkForwardCold is the forward transform with nothing in the caches:
// before every call (outside the timed region) a 4 MiB buffer is written,
// which evicts the input, the scratch buffers and the twiddles from a 1 MiB
// L2. A receiver sits between this and BenchmarkForward.
func BenchmarkForwardCold(b *testing.B) {
	flush := make([]byte, 4<<20)
	for _, n := range []int{8192, 16384} {
		p, _ := NewPlan(n)
		x := randVec(n, 1)
		y := make([]complex64, n)
		forImpls(b, fmt.Sprint(n, "/"), func(b *testing.B) {
			b.SetBytes(int64(n) * 8)
			for b.Loop() {
				b.StopTimer()
				for i := 0; i < len(flush); i += 64 {
					flush[i]++
				}
				b.StartTimer()
				p.Forward(y, x)
			}
		})
	}
}

func BenchmarkInverse128(b *testing.B) {
	p, _ := NewPlan(128)
	x := randVec(128, 2)
	y := make([]complex64, 128)
	forImpls(b, "", func(b *testing.B) {
		for b.Loop() {
			p.Inverse(y, x)
		}
	})
}

func BenchmarkGonumForward(b *testing.B) {
	for _, n := range benchSizes {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			f := fourier.NewCmplxFFT(n)
			x := make([]complex128, n)
			for i, v := range randVec(n, 1) {
				x[i] = complex128(v)
			}
			y := make([]complex128, n)
			b.SetBytes(int64(n) * 16)
			for b.Loop() {
				f.Coefficients(y, x)
			}
		})
	}
}

func TestGonumAgrees(t *testing.T) {
	const n = 4096
	x := randVec(n, 9)
	xc := make([]complex128, n)
	for i, v := range x {
		xc[i] = complex128(v)
	}
	want := fourier.NewCmplxFFT(n).Coefficients(nil, xc)
	p, _ := NewPlan(n)
	got := make([]complex64, n)
	p.Forward(got, x)
	if e := relErr(got, want); e > 1e-5 {
		t.Fatalf("rel err vs gonum %g", e)
	}
}
