package simd

import (
	"math"
	"math/rand/v2"
	"testing"
)

func eachImpl(t *testing.T, f func(t *testing.T)) {
	was := Impl()
	defer SetImpl(was)
	for _, name := range Impls() {
		if !SetImpl(name) {
			t.Fatalf("SetImpl(%q) refused", name)
		}
		t.Run(name, f)
	}
}

func TestMagnitudeCU8_BitIdentical(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	eachImpl(t, func(t *testing.T) {
		// Every (I, Q) pair, at two DC offsets.
		src := make([]byte, 2*65536)
		for v := range 65536 {
			src[2*v], src[2*v+1] = byte(v), byte(v>>8)
		}
		want, got := make([]uint16, 65536), make([]uint16, 65536)
		for _, dc := range [][2]float32{{127.5, 127.5}, {126.13, 129.87}, {100, 150}} {
			ws, gs := MagnitudeCU8Generic(want, src, dc[0], dc[1]), MagnitudeCU8(got, src, dc[0], dc[1])
			if ws != gs {
				t.Fatalf("dc %v: sum %d, want %d", dc, gs, ws)
			}
			for v := range want {
				if want[v] != got[v] {
					t.Fatalf("dc %v, I=%d Q=%d: got %d want %d", dc, byte(v), v>>8, got[v], want[v])
				}
				if want[v] > Mag8Max {
					t.Fatalf("value %d above Mag8Max", want[v])
				}
			}
		}
		// Every length and alignment around the vector widths, with guards.
		for n := range 70 {
			for off := range 3 {
				buf := make([]byte, off+2*n)
				for i := range buf {
					buf[i] = byte(rng.Uint32())
				}
				w, g := make([]uint16, n), make([]uint16, off+n+4)
				for i := range g {
					g[i] = 0xBEEF
				}
				ws := MagnitudeCU8Generic(w, buf[off:], 127.5, 127.5)
				gs := MagnitudeCU8(g[off:off+n], buf[off:], 127.5, 127.5)
				if ws != gs {
					t.Fatalf("n=%d off=%d: sum %d want %d", n, off, gs, ws)
				}
				for i, v := range g {
					want := uint16(0xBEEF)
					if i >= off && i < off+n {
						want = w[i-off]
					}
					if v != want {
						t.Fatalf("n=%d off=%d: [%d] = %d want %d", n, off, i, v, want)
					}
				}
			}
		}
	})
}

func TestMagnitudeCU8_LongSumDoesNotOverflow(t *testing.T) {
	const n = 3<<16 + 5
	src := make([]byte, 2*n) // I = Q = 0: the largest magnitude
	eachImpl(t, func(t *testing.T) {
		dst := make([]uint16, n)
		one := uint64(Magnitude8(0, 0, 127.5, 127.5))
		if sum := MagnitudeCU8(dst, src, 127.5, 127.5); sum != n*one {
			t.Fatalf("sum %d, want %d", sum, n*one)
		}
	})
}

func TestPreambleGate24_BitIdentical(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	eachImpl(t, func(t *testing.T) {
		set := 0
		for round := range 400 {
			nb := 1 + round%37
			m := make([]uint16, 8*nb+Gate24Span)
			top := []int{Mag8Max + 1, 300, 20, 2}[round%4]
			for i := range m {
				m[i] = uint16(rng.IntN(top))
				if rng.IntN(3) == 0 {
					m[i] = uint16(top - 1)
				}
			}
			for _, floor := range []uint16{0, uint16(3 * top), uint16(5 * top), 65535} {
				w, g := make([]byte, nb), make([]byte, nb+2)
				g[nb], g[nb+1] = 0xA5, 0x5A
				PreambleGate24Generic(w, m, floor)
				PreambleGate24(g[:nb], m, floor)
				for i := range w {
					if w[i] != g[i] {
						t.Fatalf("round %d floor %d byte %d: %08b want %08b", round, floor, i, g[i], w[i])
					}
					if w[i] != 0 {
						set++
					}
				}
				if g[nb] != 0xA5 || g[nb+1] != 0x5A {
					t.Fatal("wrote past the end")
				}
			}
		}
		if set == 0 {
			t.Fatal("no position ever passed: the test proves nothing")
		}
	})
}

func BenchmarkADSBKernels(b *testing.B) {
	const n = 32768
	rng := rand.New(rand.NewPCG(5, 6))
	src := make([]byte, 2*n)
	for i := range src {
		src[i] = byte(math.Round(127.5 + 4*rng.NormFloat64()))
	}
	m := make([]uint16, n+Gate24Span)
	bits := make([]byte, n/8)
	was := Impl()
	defer SetImpl(was)
	for _, name := range Impls() {
		SetImpl(name)
		b.Run("magnitude/"+name, func(b *testing.B) {
			b.SetBytes(n)
			for b.Loop() {
				MagnitudeCU8(m[:n], src, 127.5, 127.5)
			}
		})
		b.Run("gate/"+name, func(b *testing.B) {
			b.SetBytes(n)
			for b.Loop() {
				PreambleGate24(bits, m, 3000)
			}
		})
	}
}
