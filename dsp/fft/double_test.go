package fft

import (
	"errors"
	"math"
	"math/cmplx"
	"math/rand/v2"
	"strconv"
	"sync"
	"testing"
)

func randDouble(n int) []complex128 {
	r := rand.New(rand.NewPCG(uint64(n), 11))
	x := make([]complex128, n)
	for i := range x {
		x[i] = complex(r.NormFloat64(), r.NormFloat64())
	}
	return x
}

func TestDouble_MatchesNaiveDFT(t *testing.T) {
	for _, n := range []int{1, 2, 3, 4, 5, 6, 8, 9, 10, 15, 16, 30, 32, 45, 60, 64, 75, 120, 128, 240, 375, 512, 960} {
		d, err := NewDouble(n)
		if err != nil {
			t.Fatal(err)
		}
		if d.Len() != n {
			t.Fatalf("size %d reads %d", n, d.Len())
		}
		x, got := randDouble(n), make([]complex128, n)
		for sign, transform := range map[float64]func(dst, src []complex128){-1: d.Forward, 1: d.Inverse} {
			transform(got, x)
			for k := range got {
				var want complex128
				for j, v := range x {
					want += v * cmplx.Rect(1, sign*2*math.Pi*float64(j*k%n)/float64(n))
				}
				if cmplx.Abs(got[k]-want) > 1e-12*float64(n) {
					t.Fatalf("size %d, sign %v, bin %d: %v, want %v", n, sign, k, got[k], want)
				}
			}
		}
	}
}

// Long blocks keep the precision that is the reason for this transform.
func TestDouble_RoundTripOfALongBlock(t *testing.T) {
	const n = 122880 // 2^13·3·5
	d, err := NewDouble(n)
	if err != nil {
		t.Fatal(err)
	}
	x := randDouble(n)
	bins, back := make([]complex128, n), make([]complex128, n)
	d.Forward(bins, x)
	d.Inverse(back, bins)
	for i := range x {
		if cmplx.Abs(back[i]/n-x[i]) > 1e-12 {
			t.Fatalf("sample %d: %v, want %v", i, back[i]/n, x[i])
		}
	}
}

func TestDouble_RefusesOtherSizes(t *testing.T) {
	for _, n := range []int{-4, 0, 7, 14, 22, 1001} {
		if _, err := NewDouble(n); !errors.Is(err, ErrDoubleSize) {
			t.Errorf("size %d: %v", n, err)
		}
	}
}

func TestDouble_IsShared(t *testing.T) {
	const n = 7680
	x, want := randDouble(n), make([]complex128, n)
	d, _ := NewDouble(n)
	d.Forward(want, x)
	var wait sync.WaitGroup
	for range 8 {
		wait.Go(func() {
			mine, _ := NewDouble(n)
			got := make([]complex128, n)
			mine.Forward(got, x)
			for k := range got {
				if got[k] != want[k] {
					t.Errorf("bin %d differs", k)
					return
				}
			}
		})
	}
	wait.Wait()
	y := make([]complex128, n)
	if a := testing.AllocsPerRun(5, func() { d.Forward(y, x) }); a != 0 {
		t.Errorf("%v allocations", a)
	}
}

func BenchmarkDouble(b *testing.B) {
	for _, n := range []int{2048, 2560, 122880} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			d, _ := NewDouble(n)
			x, y := randDouble(n), make([]complex128, n)
			b.SetBytes(int64(n) * 16)
			for b.Loop() {
				d.Forward(y, x)
			}
		})
	}
}
