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
