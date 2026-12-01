package fft

import (
	"math"
	"math/cmplx"
	"math/rand/v2"
	"testing"

	"git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"
)

func randVec(n int, seed uint64) []complex64 {
	r := rand.New(rand.NewPCG(seed, 7))
	x := make([]complex64, n)
	for i := range x {
		x[i] = complex(float32(r.Float64()*2-1), float32(r.Float64()*2-1))
	}
	return x
}

// dft is the naive O(N²) reference in complex128.
func dft(x []complex64, sign float64) []complex128 {
	n := len(x)
	out := make([]complex128, n)
	for k := range n {
		var acc complex128
		for j, v := range x {
			s, c := math.Sincos(sign * 2 * math.Pi * float64((j*k)%n) / float64(n))
			acc += complex128(v) * complex(c, s)
		}
		out[k] = acc
	}
	return out
}

// relErr returns max|got−want| / max|want|.
func relErr(got []complex64, want []complex128) float64 {
	var e, m float64
	for i := range want {
		e = max(e, cmplx.Abs(complex128(got[i])-want[i]))
		m = max(m, cmplx.Abs(want[i]))
	}
	return e / m
}

// Every implementation of the radix-4 kernels (generic, SSE2, AVX2, NEON —
// whatever this CPU runs) goes through the whole transform.
func TestPlan_MatchesNaiveDFT(t *testing.T) {
	prev := simd.Impl()
	defer simd.SetImpl(prev)
	for _, impl := range simd.Impls() {
		simd.SetImpl(impl)
		for _, n := range []int{1, 2, 4, 8, 16, 32, 64, 128, 512, 1024, 2048} {
			x := randVec(n, uint64(n))
			p, err := NewPlan(n)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]complex64, n)
			p.Forward(got, x)
			if e := relErr(got, dft(x, -1)); e > 1e-5 {
				t.Errorf("%s: forward n=%d rel err %g", impl, n, e)
			}
			p.Inverse(got, x)
			if e := relErr(got, dft(x, +1)); e > 1e-5 {
				t.Errorf("%s: inverse n=%d rel err %g", impl, n, e)
			}
		}
	}
}

func TestPlan_InPlaceAndRoundTrip(t *testing.T) {
	for _, n := range []int{2, 8, 16384, 32768} { // odd and even stage counts
		x := randVec(n, 3)
		p, _ := NewPlan(n)
		ref := make([]complex64, n)
		p.Forward(ref, x)
		y := append([]complex64(nil), x...)
		p.Forward(y, y)
		for i := range y {
			if y[i] != ref[i] {
				t.Fatalf("n=%d in-place differs at %d", n, i)
			}
		}
		p.Inverse(y, y)
		var e float64
		for i := range y {
			e = max(e, cmplx.Abs(complex128(y[i])/complex(float64(n), 0)-complex128(x[i])))
		}
		if e > 1e-5 {
			t.Fatalf("n=%d round trip err %g", n, e)
		}
	}
	if _, err := NewPlan(12); err == nil {
		t.Fatal("size 12 accepted")
	}
}

func TestPlan_LargeSizeAgainstDFTBins(t *testing.T) {
	// N = 16384: spot-check 64 bins against the naive sum (full DFT is too slow).
	const n = 16384
	x := randVec(n, 11)
	p, _ := NewPlan(n)
	got := make([]complex64, n)
	p.Forward(got, x)
	var e, m float64
	for k := 0; k < n; k += n / 64 {
		var acc complex128
		for j, v := range x {
			s, c := math.Sincos(-2 * math.Pi * float64((j*k)%n) / n)
			acc += complex128(v) * complex(c, s)
		}
		e = max(e, cmplx.Abs(complex128(got[k])-acc))
		m = max(m, cmplx.Abs(acc))
	}
	if e/m > 1e-4 {
		t.Fatalf("rel err %g", e/m)
	}
}

func TestRealPlan_MatchesComplex(t *testing.T) {
	for _, n := range []int{2, 4, 8, 64, 1024, 2048} {
		r := rand.New(rand.NewPCG(uint64(n), 1))
		x := make([]float32, n)
		xc := make([]complex64, n)
		for i := range x {
			x[i] = float32(r.Float64()*2 - 1)
			xc[i] = complex(x[i], 0)
		}
		rp, err := NewRealPlan(n)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]complex64, n/2+1)
		rp.Forward(got, x)
		want := dft(xc, -1)[:n/2+1]
		if e := relErr(got, want); e > 1e-5 {
			t.Fatalf("n=%d rel err %g", n, e)
		}
		back := make([]float32, n)
		rp.Inverse(back, got)
		for i := range back {
			if math.Abs(float64(back[i])/float64(n)-float64(x[i])) > 1e-5 {
				t.Fatalf("n=%d inverse at %d: %v vs %v", n, i, back[i]/float32(n), x[i])
			}
		}
	}
}

func TestPlan_ZeroAllocsAndSharedTables(t *testing.T) {
	p, _ := NewPlan(4096)
	q, _ := NewPlan(4096)
	if p.t != q.t {
		t.Fatal("tables not shared through the cache")
	}
	x := randVec(4096, 5)
	y := make([]complex64, 4096)
	rp, _ := NewRealPlan(4096)
	xr := make([]float32, 4096)
	yr := make([]complex64, 2049)
	if a := testing.AllocsPerRun(10, func() {
		p.Forward(y, x)
		p.Inverse(y, y)
		rp.Forward(yr, xr)
		rp.Inverse(xr, yr)
	}); a != 0 {
		t.Fatalf("allocs=%v", a)
	}
}
