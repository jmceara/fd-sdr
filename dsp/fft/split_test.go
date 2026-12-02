package fft

import (
	"math"
	"math/cmplx"
	"slices"
	"testing"

	"git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"
)

// binsErr compares every step-th bin of got with the naive sum, as
// max|got−want| / max|want|.
func binsErr(got, x []complex64, sign float64, step int) float64 {
	n := len(x)
	var e, m float64
	for k := 0; k < n; k += step {
		var acc complex128
		for j, v := range x {
			s, c := math.Sincos(sign * 2 * math.Pi * float64((j*k)%n) / float64(n))
			acc += complex128(v) * complex(c, s)
		}
		e = max(e, cmplx.Abs(complex128(got[k])-acc))
		m = max(m, cmplx.Abs(acc))
	}
	return e / m
}

// Both plans run on every architecture and with every kernel implementation:
// NewPlan picks one per build (the split plan where its kernels are native),
// this test builds each explicitly, so the split plan is also checked through
// its generic passes and the interleaved plan stays checked on arm64.
func TestPlan_BothPlansMatchNaiveDFT(t *testing.T) {
	prev := simd.Impl()
	defer simd.SetImpl(prev)
	for _, impl := range simd.Impls() {
		simd.SetImpl(impl)
		for _, split := range []bool{false, true} {
			for _, n := range []int{16, 32, 64, 128, 256, 512, 1024, 2048, 4096, 8192, 16384, 32768} {
				step := max(1, n/64) // every bin up to 64, then a sample of 64
				p := newPlan(n, buildTables(n, split))
				x := randVec(n, uint64(n)+100)
				got := make([]complex64, n)
				p.Forward(got, x)
				if e := binsErr(got, x, -1, step); e > 1e-5 {
					t.Errorf("%s split=%v: forward n=%d rel err %g", impl, split, n, e)
				}
				p.Inverse(got, x)
				if e := binsErr(got, x, +1, step); e > 1e-5 {
					t.Errorf("%s split=%v: inverse n=%d rel err %g", impl, split, n, e)
				}
				y := slices.Clone(x)
				p.Forward(y, y)
				if e := binsErr(y, x, -1, step); e > 1e-5 {
					t.Errorf("%s split=%v: in-place n=%d rel err %g", impl, split, n, e)
				}
				if a := testing.AllocsPerRun(3, func() { p.Forward(got, x); p.Inverse(got, got) }); a != 0 {
					t.Errorf("%s split=%v: n=%d allocs=%v", impl, split, n, a)
				}
			}
		}
	}
}

func TestBuildSplitStages_Radices(t *testing.T) {
	for _, c := range []struct {
		n    int
		want []int
	}{
		{16, []int{4, 4}}, {32, []int{4, 8}}, {64, []int{4, 4, 4}}, {128, []int{4, 4, 8}},
		{256, []int{4, 8, 8}}, {512, []int{4, 4, 4, 8}}, {1024, []int{4, 4, 8, 8}},
		{8192, []int{4, 4, 8, 8, 8}}, {16384, []int{4, 8, 8, 8, 8}}, {32768, []int{4, 4, 4, 8, 8, 8}},
	} {
		var got []int
		prod := 1
		for _, s := range buildSplitStages(c.n, -1) {
			if s.s != prod || s.n != c.n/prod {
				t.Errorf("n=%d: stage n=%d s=%d at stride %d", c.n, s.n, s.s, prod)
			}
			got = append(got, s.radix)
			prod *= s.radix
		}
		if !slices.Equal(got, c.want) || prod != c.n {
			t.Errorf("n=%d: radices %v, want %v", c.n, got, c.want)
		}
	}
}

// The plan NewPlan picks follows the build; the smallest and the largest
// sizes stay on the interleaved plan everywhere.
func TestNewPlan_PicksPlan(t *testing.T) {
	for _, n := range []int{1, 2, 4, 8, 16, 128, 4096, 16384, 32768} {
		p, err := NewPlan(n)
		if err != nil {
			t.Fatal(err)
		}
		if want := simd.SplitNative() && n >= splitMin && n <= splitMax; p.t.split != want {
			t.Errorf("n=%d: split plan %v, want %v", n, p.t.split, want)
		}
	}
}
