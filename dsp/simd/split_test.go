package simd

import (
	"math"
	"math/cmplx"
	"math/rand/v2"
	"testing"
	"unsafe"
)

// Equivalence of the split layout passes with their generic references, for
// every implementation (see equiv_test.go), and of the references with the
// definitions they document.

// toSplit returns x in the split layout; fromSplit undoes it.
func toSplit(x []complex64) []complex64 {
	y := make([]complex64, len(x))
	for i, v := range x {
		SetSplit(y, i, v)
	}
	return y
}

func fromSplit(x []complex64) []complex64 {
	y := make([]complex64, len(x))
	for i := range y {
		y[i] = GetSplit(x, i)
	}
	return y
}

func TestSplit_Layout(t *testing.T) {
	x := make([]complex64, 8)
	for i := range x {
		SetSplit(x, i, complex(float32(i), float32(100+i)))
	}
	f := unsafe.Slice((*float32)(unsafe.Pointer(&x[0])), 16)
	want := []float32{0, 1, 2, 3, 100, 101, 102, 103, 4, 5, 6, 7, 104, 105, 106, 107}
	for i := range want {
		if f[i] != want[i] {
			t.Fatalf("float %d = %v, want %v (%v)", i, f[i], want[i], f)
		}
	}
	for i := range x {
		if got := GetSplit(x, i); got != complex(float32(i), float32(100+i)) {
			t.Fatalf("GetSplit(%d) = %v", i, got)
		}
	}
}

func sum4(a, b, c, d complex64) float64 { return abs64(a) + abs64(b) + abs64(c) + abs64(d) }

func TestRadix4FirstPassSplit_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(51, 52))
		for _, m := range []int{0, 4, 8, 12, 16, 64, 1020, 1024} {
			for _, off := range offsets {
				a := randomComplex(r, m, off, 1)
				b := randomComplex(r, m, (off+1)%8, 1)
				c := randomComplex(r, m, (off+2)%8, 1)
				d := randomComplex(r, m, (off+5)%8, 1)
				tw := randomComplex(r, 3*m, (off+4)%8, 1)
				out := newFbuf(8*m, (off+3)%8)
				y := out.complex()
				want := make([]complex64, 4*m)
				Radix4FirstPassSplitGeneric(want, a, b, c, d, tw)
				Radix4FirstPassSplit(y, a, b, c, d, tw)
				out.intact(t, "Radix4FirstPassSplit")
				for j := range want {
					p := j / 4
					if abs64(GetSplit(y, j)-GetSplit(want, j)) > 16*eps*sum4(a[p], b[p], c[p], d[p])*math.Sqrt2 {
						t.Fatalf("m=%d off=%d j=%d: got %v want %v", m, off, j, GetSplit(y, j), GetSplit(want, j))
					}
				}
			}
		}
	})
}

func TestRadix4PassSplit_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(53, 54))
		for _, s := range []int{4, 8, 12, 16, 64, 256} {
			for _, m := range []int{1, 2, 3, 5, 8} {
				for _, off := range offsets {
					n := m * s
					a := randomComplex(r, n, off, 1)
					b := randomComplex(r, n, (off+1)%8, 1)
					c := randomComplex(r, n, (off+2)%8, 1)
					d := randomComplex(r, n, (off+5)%8, 1)
					tw := randomComplex(r, 3*m, (off+4)%8, 1)
					out := newFbuf(8*n, (off+3)%8)
					y := out.complex()
					want := make([]complex64, 4*n)
					Radix4PassSplitGeneric(want, a, b, c, d, s, tw)
					Radix4PassSplit(y, a, b, c, d, s, tw)
					out.intact(t, "Radix4PassSplit")
					for j := range want {
						i := s*(j/(4*s)) + j%s
						tol := 16 * eps * math.Sqrt2 * sum4(GetSplit(a, i), GetSplit(b, i), GetSplit(c, i), GetSplit(d, i))
						if abs64(GetSplit(y, j)-GetSplit(want, j)) > tol {
							t.Fatalf("s=%d m=%d off=%d j=%d: got %v want %v", s, m, off, j, GetSplit(y, j), GetSplit(want, j))
						}
					}
				}
			}
		}
	})
}

func TestRadix4LastPassSplit_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(55, 56))
		for _, s := range []int{0, 4, 8, 12, 64, 256, 1028} {
			for _, off := range offsets {
				a := randomComplex(r, s, off, 1)
				b := randomComplex(r, s, (off+1)%8, 1)
				c := randomComplex(r, s, (off+2)%8, 1)
				d := randomComplex(r, s, (off+5)%8, 1)
				out := newFbuf(8*s, (off+3)%8)
				y := out.complex()
				want := make([]complex64, 4*s)
				Radix4LastPassSplitGeneric(want, a, b, c, d)
				Radix4LastPassSplit(y, a, b, c, d)
				out.intact(t, "Radix4LastPassSplit")
				for j := range want {
					if y[j] != want[j] { // additions only: the same operations in the same order
						t.Fatalf("s=%d off=%d j=%d: got %v want %v", s, off, j, y[j], want[j])
					}
				}
			}
		}
	})
}

func sum8(x []complex64, step, i int) (sum float64) {
	for k := range 8 {
		sum += abs64(GetSplit(x, k*step+i))
	}
	return sum
}

func TestRadix8PassSplit_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(57, 58))
		for _, s := range []int{4, 8, 12, 16, 64} {
			for _, m := range []int{1, 2, 3, 8} {
				for _, gap := range []int{0, 8} {
					for _, off := range offsets {
						for _, inv := range []bool{false, true} {
							n, step := 8*m*s, m*s+gap
							x := randomComplex(r, 7*step+m*s, off, 1)
							tw := randomComplex(r, 7*m, (off+4)%8, 1)
							out := newFbuf(2*n, (off+3)%8)
							y := out.complex()
							want := make([]complex64, n)
							Radix8PassSplitGeneric(want, x, step, s, tw, inv)
							Radix8PassSplit(y, x, step, s, tw, inv)
							out.intact(t, "Radix8PassSplit")
							for j := range want {
								i := s*(j/(8*s)) + j%s
								if abs64(GetSplit(y, j)-GetSplit(want, j)) > 16*eps*math.Sqrt2*sum8(x, step, i) {
									t.Fatalf("s=%d m=%d gap=%d off=%d inv=%v j=%d: got %v want %v",
										s, m, gap, off, inv, j, GetSplit(y, j), GetSplit(want, j))
								}
							}
						}
					}
				}
			}
		}
	})
}

func TestRadix8LastPassSplit_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(59, 60))
		for _, s := range []int{0, 4, 8, 12, 64, 256} {
			for _, gap := range []int{0, 8} {
				for _, off := range offsets {
					for _, inv := range []bool{false, true} {
						step := s + gap
						x := randomComplex(r, 7*step+s, off, 1)
						out := newFbuf(16*s, (off+3)%8)
						y := out.complex()
						want := make([]complex64, 8*s)
						Radix8LastPassSplitGeneric(want, x, step, inv)
						Radix8LastPassSplit(y, x, step, inv)
						out.intact(t, "Radix8LastPassSplit")
						for j := range want {
							if abs64(y[j]-want[j]) > 16*eps*sum8(x, step, j%s) {
								t.Fatalf("s=%d gap=%d off=%d inv=%v j=%d: got %v want %v", s, gap, off, inv, j, y[j], want[j])
							}
						}
					}
				}
			}
		}
	})
}

// The split radix-4 references are the interleaved ones on another layout.
func TestRadix4SplitGenerics_MatchInterleaved(t *testing.T) {
	r := rand.New(rand.NewPCG(61, 62))
	const s, m = 8, 3
	n := m * s
	in := make([][]complex64, 4)
	for i := range in {
		in[i] = make([]complex64, n)
		randC(r, in[i], 1)
	}
	a, b, c, d := in[0], in[1], in[2], in[3]
	tw := make([]complex64, 3*n)
	randC(r, tw, 1)

	want := make([]complex64, 4*n)
	got := make([]complex64, 4*n)
	Radix4PassGeneric(want, a, b, c, d, s, tw)
	Radix4PassSplitGeneric(got, toSplit(a), toSplit(b), toSplit(c), toSplit(d), s, tw)
	for j, v := range fromSplit(got) {
		if abs64(v-want[j]) > 1e-5 {
			t.Fatalf("pass j=%d: got %v want %v", j, v, want[j])
		}
	}

	// First pass: twiddle k of butterfly p is value 12·(p/4)+4·(k−1)+p%4.
	stw := make([]complex64, 3*n)
	for p := range n {
		for k := range 3 {
			SetSplit(stw, 12*(p/4)+4*k+p%4, tw[k*n+p])
		}
	}
	Radix4FirstPassGeneric(want, a, b, c, d, tw[:n], tw[n:2*n], tw[2*n:])
	Radix4FirstPassSplitGeneric(got, a, b, c, d, stw)
	for j, v := range fromSplit(got) {
		if abs64(v-want[j]) > 1e-5 {
			t.Fatalf("first pass j=%d: got %v want %v", j, v, want[j])
		}
	}

	// Last pass: one group, unit twiddles.
	one := []complex64{1, 1, 1}
	Radix4PassGeneric(want, a, b, c, d, n, one)
	Radix4LastPassSplitGeneric(got, toSplit(a), toSplit(b), toSplit(c), toSplit(d))
	for j, v := range got {
		if abs64(v-want[j]) > 1e-5 {
			t.Fatalf("last pass j=%d: got %v want %v", j, v, want[j])
		}
	}
}

// The radix-8 references against the definition: the 8-point DFT of the
// eight parts in float64, times the twiddle.
func TestRadix8SplitGenerics_MatchDefinition(t *testing.T) {
	r := rand.New(rand.NewPCG(63, 64))
	const s, m, step = 4, 2, 12
	x := make([]complex64, 7*step+m*s)
	randC(r, x, 1)
	tw := make([]complex64, 7*m)
	randC(r, tw, 1)
	for _, inv := range []bool{false, true} {
		sign := -1.0
		if inv {
			sign = 1
		}
		bin := func(i, k int) (acc complex128) {
			for part := range 8 {
				acc += complex128(GetSplit(x, part*step+i)) * cmplx.Rect(1, sign*2*math.Pi*float64(part*k)/8)
			}
			return acc
		}
		y := make([]complex64, 8*m*s)
		Radix8PassSplitGeneric(y, x, step, s, tw, inv)
		for j := range y {
			p, k, q := j/(8*s), (j/s)%8, j%s
			want := bin(s*p+q, k)
			if k > 0 {
				want *= complex128(tw[7*p+k-1])
			}
			if got := GetSplit(y, j); cmplx.Abs(complex128(got)-want) > 1e-5 {
				t.Fatalf("inv=%v j=%d: got %v want %v", inv, j, got, want)
			}
		}
		last := make([]complex64, 8*m*s)
		Radix8LastPassSplitGeneric(last, x, step, inv)
		for j, got := range last {
			if want := bin(j%(m*s), j/(m*s)); cmplx.Abs(complex128(got)-want) > 1e-5 {
				t.Fatalf("last pass inv=%v j=%d: got %v want %v", inv, j, got, want)
			}
		}
	}
}

func TestSplitKernels_ZeroAllocs(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		const n = 1024
		a, b, c, d := make([]complex64, n), make([]complex64, n), make([]complex64, n), make([]complex64, n)
		o := make([]complex64, 4*n)
		x := make([]complex64, 8*n)
		tw := make([]complex64, 7*n)
		if allocs := testing.AllocsPerRun(20, func() {
			Radix4FirstPassSplit(o, a, b, c, d, tw[:3*n])
			Radix4PassSplit(o, a, b, c, d, 4, tw[:3*n/4])
			Radix4LastPassSplit(o, a, b, c, d)
			Radix8PassSplit(o, x, 128, 4, tw[:7*32], false)
			Radix8LastPassSplit(o, x, n, true)
		}); allocs != 0 {
			t.Fatalf("allocs=%v", allocs)
		}
	})
}
