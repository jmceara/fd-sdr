package simd

import (
	"math"
	"math/cmplx"
	"math/rand/v2"
	"testing"
	"unsafe"
)

// Equivalence of every kernel with its generic reference, for every
// implementation this machine can run (forEachImpl forces each one through
// SetImpl, so SSE2 and AVX2 are both exercised on an AVX2 CPU). Inputs are
// random, lengths odd and even around every vector block, and slices start at
// every 4-byte offset of a 32-byte line (complex64 only needs 4-byte
// alignment). Guard zones around every output catch stray stores.

const eps = 1.0 / (1 << 24) // float32 unit roundoff

var (
	sizes   = []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 11, 15, 16, 17, 23, 31, 32, 33, 63, 64, 65, 127, 128, 129, 255, 1023, 1025, 4099}
	offsets = []int{0, 1, 2, 3, 5, 7} // in float32 units: 4 bytes
)

const sentinel = float32(-12345.25)
const guard = 16 // floats on each side of a buffer

func forEachImpl(t *testing.T, fn func(t *testing.T)) {
	t.Helper()
	prev := Impl()
	t.Cleanup(func() { SetImpl(prev) })
	for _, name := range Impls() {
		if !SetImpl(name) {
			t.Fatalf("SetImpl(%q) refused a listed implementation", name)
		}
		t.Run(name, fn)
	}
}

// fbuf is a float32 buffer with guard zones; c/f view the payload starting
// off floats after the front guard.
type fbuf struct {
	all    []float32
	lo, hi int
}

func newFbuf(nFloats, off int) fbuf {
	all := make([]float32, guard+off+nFloats+guard)
	for i := range all {
		all[i] = sentinel
	}
	return fbuf{all: all, lo: guard + off, hi: guard + off + nFloats}
}

func (b fbuf) floats() []float32 { return b.all[b.lo:b.hi:b.hi] }

func (b fbuf) complex() []complex64 {
	n := (b.hi - b.lo) / 2
	if n == 0 {
		return []complex64{}
	}
	return unsafe.Slice((*complex64)(unsafe.Pointer(&b.all[b.lo])), n)
}

func (b fbuf) intact(t *testing.T, what string) {
	t.Helper()
	for i, v := range b.all {
		if (i < b.lo || i >= b.hi) && math.Float32bits(v) != math.Float32bits(sentinel) {
			t.Fatalf("%s: store outside the slice at float %d (payload %d..%d)", what, i, b.lo, b.hi)
		}
	}
}

func randC(r *rand.Rand, x []complex64, scale float64) {
	for i := range x {
		x[i] = complex(float32((r.Float64()*2-1)*scale), float32((r.Float64()*2-1)*scale))
	}
}

func randomComplex(r *rand.Rand, n, off int, scale float64) []complex64 {
	b := newFbuf(2*n, off)
	x := b.complex()
	randC(r, x, scale)
	return x
}

func abs64(c complex64) float64 { return cmplx.Abs(complex128(c)) }

func TestMul_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(1, 2))
		for _, n := range sizes {
			for _, off := range offsets {
				a := randomComplex(r, n, (off+1)%8, 1)
				b := randomComplex(r, n, (off+3)%8, 1e3)
				out := newFbuf(2*n, off)
				dst := out.complex()
				want := make([]complex64, n)
				MulGeneric(want, a, b)
				Mul(dst, a, b)
				out.intact(t, "Mul")
				for i := range want {
					tol := 8 * eps * abs64(a[i]) * abs64(b[i])
					if abs64(dst[i]-want[i]) > tol {
						t.Fatalf("n=%d off=%d i=%d: got %v want %v", n, off, i, dst[i], want[i])
					}
				}
				// In place: dst aliasing a, then b.
				c := append([]complex64(nil), a...)
				Mul(c, c, b)
				d := append([]complex64(nil), b...)
				Mul(d, a, d)
				for i := range want {
					if c[i] != dst[i] || d[i] != dst[i] {
						t.Fatalf("n=%d i=%d: aliased result differs", n, i)
					}
				}
			}
		}
	})
}

// r4Tol bounds the rounding difference of one radix-4 output: a few ulps of
// the butterfly's input magnitude times the twiddle.
func r4Tol(a, b, c, d, w complex64) float64 {
	return 16 * eps * (abs64(a) + abs64(b) + abs64(c) + abs64(d)) * max(1, abs64(w))
}

func TestRadix4Pass_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(3, 4))
		for _, s := range []int{1, 2, 3, 4, 5, 6, 8, 12, 16, 20, 64, 256} {
			for _, m := range []int{1, 2, 3, 5, 8} {
				for _, off := range offsets {
					n := m * s
					if s > 1 {
						n += off % 2 // a trailing partial group is ignored
					}
					a := randomComplex(r, n, off, 1)
					b := randomComplex(r, n, (off+1)%8, 1)
					c := randomComplex(r, n, (off+2)%8, 1)
					d := randomComplex(r, n, (off+5)%8, 1)
					tw := randomComplex(r, 3*m, (off+4)%8, 1)
					out := newFbuf(8*m*s, (off+3)%8)
					y := out.complex()
					want := make([]complex64, 4*m*s)
					Radix4PassGeneric(want, a, b, c, d, s, tw)
					Radix4Pass(y, a, b, c, d, s, tw)
					out.intact(t, "Radix4Pass")
					for j := range want {
						p, k, q := j/(4*s), (j/s)%4, j%s
						i := s*p + q
						w := complex64(1)
						if k > 0 {
							w = tw[3*p+k-1]
						}
						if abs64(y[j]-want[j]) > r4Tol(a[i], b[i], c[i], d[i], w) {
							t.Fatalf("s=%d m=%d off=%d j=%d: got %v want %v", s, m, off, j, y[j], want[j])
						}
					}
				}
			}
		}
	})
}

func TestRadix4FirstPass_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(13, 14))
		for _, m := range sizes {
			for _, off := range offsets {
				a := randomComplex(r, m, off, 1)
				b := randomComplex(r, m, (off+1)%8, 1)
				c := randomComplex(r, m, (off+2)%8, 1)
				d := randomComplex(r, m, (off+5)%8, 1)
				w1 := randomComplex(r, m, (off+4)%8, 1)
				w2 := randomComplex(r, m, (off+6)%8, 1)
				w3 := randomComplex(r, m, (off+7)%8, 1)
				out := newFbuf(8*m, (off+3)%8)
				y := out.complex()
				want := make([]complex64, 4*m)
				Radix4FirstPassGeneric(want, a, b, c, d, w1, w2, w3)
				Radix4FirstPass(y, a, b, c, d, w1, w2, w3)
				out.intact(t, "Radix4FirstPass")
				for j := range want {
					p := j / 4
					w := [4]complex64{1, w1[p], w2[p], w3[p]}[j%4]
					if abs64(y[j]-want[j]) > r4Tol(a[p], b[p], c[p], d[p], w) {
						t.Fatalf("m=%d off=%d j=%d: got %v want %v", m, off, j, y[j], want[j])
					}
				}
			}
		}
	})
}

func TestPowerAndMagnitude_MatchGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(5, 6))
		for _, n := range sizes {
			for _, off := range offsets {
				x := randomComplex(r, n, (off+2)%8, 10)
				const scale = 0.37
				want := make([]float32, n)
				pb := newFbuf(n, off)
				PowerGeneric(want, x, scale)
				Power(pb.floats(), x, scale)
				pb.intact(t, "Power")
				for i, v := range pb.floats() {
					if math.Abs(float64(v-want[i])) > 2*eps*float64(want[i]) {
						t.Fatalf("Power n=%d off=%d i=%d: got %v want %v", n, off, i, v, want[i])
					}
				}
				mb := newFbuf(n, off)
				MagnitudeGeneric(want, x)
				Magnitude(mb.floats(), x)
				mb.intact(t, "Magnitude")
				for i, v := range mb.floats() {
					if math.Abs(float64(v-want[i])) > 2*eps*float64(want[i]) {
						t.Fatalf("Magnitude n=%d off=%d i=%d: got %v want %v", n, off, i, v, want[i])
					}
				}
			}
		}
	})
}

func TestDotRC_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(7, 8))
		for _, n := range append(sizes, 1143, 2285) {
			for _, off := range offsets {
				tb := newFbuf(n, off)
				taps := tb.floats()
				for i := range taps {
					taps[i] = float32(r.Float64()*2 - 1)
				}
				x := randomComplex(r, n+3, (off+5)%8, 1) // longer than taps: only n used
				want := DotRCGeneric(taps, x)
				got := DotRC(taps, x)
				var bound float64
				for i, h := range taps {
					bound += math.Abs(float64(h)) * abs64(x[i])
				}
				if abs64(got-want) > float64(n+4)*eps*bound+1e-30 {
					t.Fatalf("n=%d off=%d: got %v want %v (bound %g)", n, off, got, want, bound)
				}
			}
		}
	})
}

func TestDotRR_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(9, 10))
		for _, n := range append(sizes, 77, 1143) {
			for _, off := range offsets {
				tb, xb := newFbuf(n, off), newFbuf(n+3, (off+5)%8)
				taps, x := tb.floats(), xb.floats()
				var bound float64
				for i := range taps {
					taps[i] = float32(r.Float64()*2 - 1)
				}
				for i := range x {
					x[i] = float32(r.Float64()*2 - 1)
				}
				for i, h := range taps {
					bound += math.Abs(float64(h) * float64(x[i]))
				}
				want, got := DotRRGeneric(taps, x), DotRR(taps, x)
				if math.Abs(float64(got-want)) > float64(n+4)*eps*bound+1e-30 {
					t.Fatalf("n=%d off=%d: got %v want %v (bound %g)", n, off, got, want, bound)
				}
			}
		}
	})
}

// FIRRRStep gives, bit for bit, the DotRR of each window, on every path.
func TestFIRRRStep_SameBitsAsDotRR(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(11, 12))
		for _, w := range []int{1, 3, 4, 8, 16, 20, 77, 80} {
			for _, step := range []int{1, 2, 3, 5} {
				taps := make([]float32, w)
				for i := range taps {
					taps[i] = float32(r.Float64()*2 - 1)
				}
				n := 37
				x := make([]float32, (n-1)*step+w)
				for i := range x {
					x[i] = float32(r.Float64()*2 - 1)
				}
				dst := make([]float32, n)
				FIRRRStep(dst, taps, x, step)
				for j, v := range dst {
					if want := DotRR(taps, x[j*step:]); v != want {
						t.Fatalf("w=%d step=%d j=%d: %v, DotRR %v", w, step, j, v, want)
					}
				}
			}
		}
	})
}

// NLMS16 follows its generic twin: predictions and weights within rounding
// after a run long enough to adapt (a tone in noise).
func TestNLMS16_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(13, 14))
		const n = 3000
		line := make([]float32, n+15)
		for i := range line {
			line[i] = float32(0.5*math.Sin(float64(i)*0.3) + 0.1*(r.Float64()*2-1))
		}
		x := line[15:]
		var wg, wv [16]float32
		yg, yv := make([]float32, n), make([]float32, n)
		NLMS16Generic(&wg, line, x, yg, 0.004, 1e-9)
		for p := 0; p < n; p += 700 { // pieces: the state carries over
			e := min(n, p+700)
			NLMS16(&wv, line[p:], x[p:e], yv[p:e], 0.004, 1e-9)
		}
		for i := range yg {
			if d := math.Abs(float64(yg[i] - yv[i])); d > 1e-5 {
				t.Fatalf("y[%d]: %v, generic %v", i, yv[i], yg[i])
			}
		}
		for k := range wg {
			if d := math.Abs(float64(wg[k] - wv[k])); d > 1e-5 {
				t.Fatalf("w[%d]: %v, generic %v", k, wv[k], wg[k])
			}
		}
		if p := yg[n-1] / x[n-1]; !(p > 0.3) {
			t.Fatalf("predictor did not adapt (y/x = %v)", p)
		}
	})
}

// randomBytes returns n random bytes starting off bytes into a fresh buffer.
func randomBytes(r *rand.Rand, n, off int) []byte {
	b := make([]byte, n+off+guard)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b[off : off+n : off+n]
}

func TestCU8_BitIdentical(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(9, 10))
		for _, n := range sizes {
			for off := range 32 {
				src := randomBytes(r, 2*n+1, off) // one spare byte: only 2n used
				out := newFbuf(2*n, off%8)
				want := make([]complex64, n)
				CU8Generic(want, src)
				CU8(out.complex(), src)
				out.intact(t, "CU8")
				for i, v := range out.complex() {
					if math.Float32bits(real(v)) != math.Float32bits(real(want[i])) ||
						math.Float32bits(imag(v)) != math.Float32bits(imag(want[i])) {
						t.Fatalf("n=%d off=%d i=%d: got %v want %v", n, off, i, v, want[i])
					}
				}
			}
		}
		// Every byte value in both lanes equals the table.
		src := make([]byte, 512)
		for v := range 256 {
			src[2*v], src[2*v+1] = byte(v), byte(255-v)
		}
		dst := make([]complex64, 256)
		CU8(dst, src)
		for v := range 256 {
			if real(dst[v]) != cu8LUT[v] || imag(dst[v]) != cu8LUT[255-v] {
				t.Fatalf("byte %d: got %v want (%v,%v)", v, dst[v], cu8LUT[v], cu8LUT[255-v])
			}
		}
	})
}

func TestCS16_BitIdentical(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(11, 12))
		for _, n := range sizes {
			for off := range 32 {
				src := randomBytes(r, 4*n+3, off)
				out := newFbuf(2*n, off%8)
				want := make([]complex64, n)
				CS16Generic(want, src)
				CS16(out.complex(), src)
				out.intact(t, "CS16")
				for i, v := range out.complex() {
					if v != want[i] {
						t.Fatalf("n=%d off=%d i=%d: got %v want %v", n, off, i, v, want[i])
					}
				}
			}
		}
		// Extremes: −32768, 32767, 0, −1 in every lane position of a vector.
		src := make([]byte, 4*16)
		vals := []uint16{0x8000, 0x7fff, 0, 0xffff}
		for i := range 32 {
			src[2*i], src[2*i+1] = byte(vals[i%4]), byte(vals[i%4]>>8)
		}
		dst := make([]complex64, 16)
		CS16(dst, src)
		want := []float32{-1, 32767.0 / 32768.0, 0, -1.0 / 32768.0}
		for i, v := range dst {
			if real(v) != want[(2*i)%4] || imag(v) != want[(2*i+1)%4] {
				t.Fatalf("i=%d got %v", i, v)
			}
		}
	})
}

func TestKernels_ZeroAllocs(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		const n = 1029
		a, b, c, d := make([]complex64, n), make([]complex64, n), make([]complex64, n), make([]complex64, n)
		o := make([]complex64, 4*n)
		tw := make([]complex64, 3*n)
		f := make([]float32, n)
		raw := make([]byte, 4*n)
		var sink complex64
		if allocs := testing.AllocsPerRun(20, func() {
			Radix4Pass(o, a, b, c, d, 4, tw)
			Radix4FirstPass(o, a, b, c, d, a, b, c)
			Mul(a, b, c)
			Power(f, a, 2)
			Magnitude(f, a)
			sink += DotRC(f, a)
			CU8(a, raw)
			CS16(a, raw)
		}); allocs != 0 {
			t.Fatalf("allocs=%v", allocs)
		}
		_ = sink
	})
}

// Stack buffers stay on the stack: the dispatch uses direct calls and the
// assembly is //go:noescape, so a caller's local arrays do not escape.
func TestKernels_StackBuffersDoNotEscape(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		if allocs := testing.AllocsPerRun(20, func() {
			var a, b, dst [64]complex64
			var p [64]float32
			Mul(dst[:], a[:], b[:])
			Power(p[:], dst[:], 1)
			_ = DotRC(p[:], dst[:])
		}); allocs != 0 {
			t.Fatalf("allocs=%v", allocs)
		}
	})
}

// MulAcc's kernel fuses the products into the sum (FMA): the result agrees
// with the generic one to a few ulps of |dst| + |a|·|b|.
func TestMulAcc_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(5, 6))
		for _, n := range sizes {
			for _, off := range offsets {
				a := randomComplex(r, n, (off+1)%8, 1)
				b := randomComplex(r, n, (off+3)%8, 1e3)
				acc := randomComplex(r, n, (off+5)%8, 1e3)
				out := newFbuf(2*n, off)
				dst := out.complex()
				copy(dst, acc)
				want := append([]complex64(nil), acc...)
				MulAccGeneric(want, a, b)
				MulAcc(dst, a, b)
				out.intact(t, "MulAcc")
				for i := range want {
					tol := 8 * eps * (abs64(acc[i]) + abs64(a[i])*abs64(b[i]))
					if abs64(dst[i]-want[i]) > tol {
						t.Fatalf("n=%d off=%d i=%d: got %v want %v", n, off, i, dst[i], want[i])
					}
				}
			}
		}
	})
}

// CU8Affine: the byte moments are exact integers on every path; the samples
// match the reference within a few roundings (fused multiply-adds), across
// the 1024-sample chunks of the vector path.
func TestCU8Affine_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(21, 22))
		k := [5]float32{1 / 127.5, -1.0123, 1.07 / 127.5, -0.031 / 127.5, -1.052}
		lens := append(append([]int(nil), sizes...), 1024, 1040, 2047, 2048, 3001)
		for _, n := range lens {
			for _, off := range []int{0, 1, 3, 7} {
				src := randomBytes(r, 2*n+1, off)
				out := newFbuf(2*n, off%8)
				want := make([]complex64, n)
				wm := CU8AffineGeneric(want, src, k)
				gm := CU8Affine(out.complex(), src, k)
				out.intact(t, "CU8Affine")
				if gm != wm {
					t.Fatalf("n=%d off=%d: moments %v, want %v", n, off, gm, wm)
				}
				tr := 4 * eps * (math.Abs(float64(k[0]))*255 + math.Abs(float64(k[1])))
				ti := 4 * eps * (math.Abs(float64(k[2]))*255 + math.Abs(float64(k[3]))*255 + math.Abs(float64(k[4])))
				for i, v := range out.complex() {
					if math.Abs(float64(real(v)-real(want[i]))) > tr || math.Abs(float64(imag(v)-imag(want[i]))) > ti {
						t.Fatalf("n=%d off=%d i=%d: got %v want %v", n, off, i, v, want[i])
					}
				}
			}
		}
		// The extreme bytes in every lane: 255² summed over a whole chunk stays exact.
		src := make([]byte, 2*1024)
		for i := range src {
			src[i] = 255
		}
		dst := make([]complex64, 1024)
		m := CU8Affine(dst, src, k)
		if want := [5]float64{255 * 1024, 255 * 1024, 255 * 255 * 1024, 255 * 255 * 1024, 255 * 255 * 1024}; m != want {
			t.Fatalf("all-255 moments %v, want %v", m, want)
		}
	})
}

// FIRRC: every output within the dot-product bound of its reference, for tap
// counts odd and even around the vector pairs and output counts around the
// eight-output block.
func TestFIRRC_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(23, 24))
		for _, w := range []int{1, 2, 3, 4, 5, 6, 7, 8, 13, 31, 32, 33, 35, 64, 65} {
			taps := make([]float32, w)
			for i := range taps {
				taps[i] = r.Float32()*2 - 1
			}
			for _, n := range []int{0, 1, 7, 8, 9, 15, 16, 17, 64, 1023, 1024} {
				x := make([]complex64, n+w-1)
				for i := range x {
					x[i] = complex(r.Float32()*2-1, r.Float32()*2-1)
				}
				out := newFbuf(2*n, n%8)
				want := make([]complex64, n)
				FIRRCGeneric(want, taps, x)
				FIRRC(out.complex(), taps, x)
				out.intact(t, "FIRRC")
				for j, v := range out.complex() {
					var bound float64
					for k, tk := range taps {
						bound += math.Abs(float64(tk)) * cmplx.Abs(complex128(x[j+k]))
					}
					if cmplx.Abs(complex128(v-want[j])) > 2*float64(w)*eps*bound+1e-30 {
						t.Fatalf("w=%d n=%d j=%d: got %v want %v", w, n, j, v, want[j])
					}
				}
			}
		}
	})
}

// Horner: within a few roundings per column of the reference, for column
// counts and bin counts around the eight-bin block and |w| = 1 (DFT twiddles).
func TestHorner_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(25, 26))
		for _, cols := range []int{2, 4, 16} {
			for _, n := range []int{0, 1, 7, 8, 9, 16, 63, 64, 65, 128} {
				stride := n + 13
				z := make([]complex64, cols*stride)
				for i := range z {
					z[i] = complex(r.Float32()*2-1, r.Float32()*2-1)
				}
				w, h := make([]complex64, n), make([]complex64, n)
				for i := range w {
					s, c := math.Sincos(r.Float64() * 2 * math.Pi)
					w[i] = complex(float32(c), float32(s))
					h[i] = complex(r.Float32()*2-1, r.Float32()*2-1)
				}
				out := newFbuf(2*n, n%8)
				want := make([]complex64, n)
				HornerGeneric(want, z, stride, cols, w, h)
				Horner(out.complex(), z, stride, cols, w, h)
				out.intact(t, "Horner")
				for i, v := range out.complex() {
					bound := 8 * float64(cols) * eps * float64(cols) * 1.5 * cmplx.Abs(complex128(h[i]))
					if cmplx.Abs(complex128(v-want[i])) > bound {
						t.Fatalf("cols=%d n=%d i=%d: got %v want %v", cols, n, i, v, want[i])
					}
				}
			}
		}
	})
}

// CU8AffineCols: the same samples as the reference at the same column
// positions (every other position untouched), exact moments, for starts on
// and off a row and lengths around the 64-sample block and 1024-sample call.
// The conversion without moments writes the same bits as CU8AffineCols
// (same operations), including runs longer than one call of the moment
// kernel (16 tiles).
func TestCU8AffineColsNoMoments_SameValues(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(29, 30))
		k := [5]float32{1 / 127.5, -1.0123, 1.07 / 127.5, -0.031 / 127.5, -1.052}
		const sentinel = complex(-7, 7)
		for _, n := range []int{0, 1, 15, 16, 63, 64, 65, 1023, 1088, 4160, 13312} {
			for _, p := range []int{0, 1, 16, 37, 3072} {
				stride := (p+n)/16 + 9
				src := randomBytes(r, 2*n, p%8)
				got, want := make([]complex64, 16*stride), make([]complex64, 16*stride)
				for i := range got {
					got[i], want[i] = sentinel, sentinel
				}
				CU8AffineCols(want, stride, p, src, k)
				CU8AffineColsNoMoments(got, stride, p, src, k)
				for i := range got {
					if got[i] != want[i] {
						t.Fatalf("n=%d p=%d pos=%d: got %v want %v", n, p, i, got[i], want[i])
					}
				}
			}
		}
	})
}

func TestCU8AffineCols_MatchesGeneric(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(27, 28))
		k := [5]float32{1 / 127.5, -1.0123, 1.07 / 127.5, -0.031 / 127.5, -1.052}
		const sentinel = complex(-7, 7)
		for _, n := range []int{0, 1, 15, 16, 63, 64, 65, 128, 1023, 1024, 1088, 2055, 4160} {
			for _, p := range []int{0, 1, 16, 37, 3072} {
				stride := (p+n)/16 + 9
				src := randomBytes(r, 2*n, p%8)
				got, want := make([]complex64, 16*stride), make([]complex64, 16*stride)
				for i := range got {
					got[i], want[i] = sentinel, sentinel
				}
				wm := CU8AffineColsGeneric(want, stride, p, src, k)
				gm := CU8AffineCols(got, stride, p, src, k)
				if gm != wm {
					t.Fatalf("n=%d p=%d: moments %v, want %v", n, p, gm, wm)
				}
				tr := 4 * eps * (math.Abs(float64(k[0]))*255 + math.Abs(float64(k[1])))
				ti := 4 * eps * (math.Abs(float64(k[2]))*255 + math.Abs(float64(k[3]))*255 + math.Abs(float64(k[4])))
				for i := range got {
					g, w := got[i], want[i]
					if (g == sentinel) != (w == sentinel) ||
						math.Abs(float64(real(g)-real(w))) > tr || math.Abs(float64(imag(g)-imag(w))) > ti {
						t.Fatalf("n=%d p=%d pos=%d: got %v want %v", n, p, i, g, w)
					}
				}
				// And the values are CU8Affine's, sample by sample.
				flat := make([]complex64, n)
				CU8AffineGeneric(flat, src, k)
				for s, v := range flat {
					q := p + s
					if w := want[(q&15)*stride+q>>4]; w != v {
						t.Fatalf("reference misplaces sample %d", s)
					}
				}
			}
		}
	})
}

// FIRRC gives the same bits for an output whichever call computed it: a
// block cut into calls of any length equals the whole block (streaming
// filters rely on it).
func TestFIRRC_SameBitsWhereverTheBlockIsCut(t *testing.T) {
	forEachImpl(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(25, 26))
		for _, w := range []int{1, 2, 5, 8, 35, 64} {
			taps := make([]float32, w)
			for i := range taps {
				taps[i] = r.Float32()*2 - 1
			}
			const n = 200
			x := make([]complex64, n+w-1)
			for i := range x {
				x[i] = complex(r.Float32()*2-1, r.Float32()*2-1)
			}
			whole := make([]complex64, n)
			FIRRC(whole, taps, x)
			for _, step := range []int{1, 3, 7, 9, 13} {
				got := make([]complex64, n)
				for j := 0; j < n; j += step {
					e := min(j+step, n)
					FIRRC(got[j:e], taps, x[j:e+w-1])
				}
				for j := range got {
					if got[j] != whole[j] {
						t.Fatalf("w=%d step=%d j=%d: %v, whole block %v", w, step, j, got[j], whole[j])
					}
				}
			}
		}
	})
}
