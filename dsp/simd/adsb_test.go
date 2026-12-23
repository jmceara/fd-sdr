package simd

import (
	"bytes"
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
		for _, dc := range [][2]uint16{{2040, 2040}, {DC8(126.13), DC8(129.87)}, {1600, 2400}, {0, 4080}} {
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
				ws := MagnitudeCU8Generic(w, buf[off:], 2040, 2040)
				gs := MagnitudeCU8(g[off:off+n], buf[off:], 2040, 2040)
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
		one := uint64(Magnitude8(0, 0, 2040, 2040))
		if sum := MagnitudeCU8(dst, src, 2040, 2040); sum != n*one {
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
			for _, floor := range []uint16{0, uint16(top), uint16(3 * top), 32767} {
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

func TestMagnitudeCU8_IsAMagnitude(t *testing.T) {
	for v := range 65536 {
		i, q := byte(v), byte(v>>8)
		want := Mag8Scale * math.Hypot(float64(i)-127.5, float64(q)-127.5)
		got := float64(Magnitude8(i, q, 2040, 2040))
		if want > Mag8Max*0.99 {
			if got < Mag8Max*0.96 {
				t.Fatalf("I=%d Q=%d: %.0f, want %.0f", i, q, got, want)
			}
			continue
		}
		if got > want*1.01+2 || got < want*0.965-2 {
			t.Fatalf("I=%d Q=%d: %.0f, want %.0f", i, q, got, want)
		}
	}
}

func TestPPM24_TableFollowsFromTheGeometry(t *testing.T) {
	overlap := func(a0, a1, b0, b1 int) int { return max(0, min(a1, b1)-max(a0, b0)) }
	for p, w := range PPM24 {
		for k, got := range w {
			if want := overlap(5*k, 5*k+5, p, p+6) - overlap(5*k, 5*k+5, p+6, p+12); int(got) != want {
				t.Errorf("phase %d sample %d: %d, want %d", p, k, got, want)
			}
		}
	}
}

func TestPPM24_BitIdentical(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	eachImpl(t, func(t *testing.T) {
		for round := range 600 {
			phase, n := round%5, 1+rng.IntN(14)
			m := make([]uint16, (phase+12*(8*n-1))/5+SliceSpan+1)
			for i := range m {
				m[i] = uint16(rng.IntN(Mag8Max + 1))
				if rng.IntN(4) == 0 {
					m[i] = Mag8Max * uint16(rng.IntN(2))
				}
			}
			want, got := make([]int16, 8*n), make([]int16, 8*n+1)
			got[8*n] = 0x5A5A
			SlicePPM24Generic(want, m, phase)
			SlicePPM24(got[:8*n], m, phase)
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("round %d phase %d bit %d: %d, want %d", round, phase, i, got[i], want[i])
				}
			}
			var lv LevelsPPM24
			for p := range 5 {
				lv.Mid[p], lv.Before[p], lv.After[p] = int16(rng.IntN(4000)-2000), int16(rng.IntN(4000)-2000), int16(rng.IntN(4000)-2000)
			}
			if round%7 == 0 {
				lv.Mid[phase] = want[0] // on the level: a 0
			}
			w1, g1, w2, g2 := make([]byte, n), make([]byte, n+1), make([]byte, n), make([]byte, n+1)
			g1[n], g2[n] = 0xA5, 0xA5
			ws, gs := DecidePPM24Generic(w1, want, &lv.Mid, phase), DecidePPM24(g1[:n], want, &lv.Mid, phase)
			if ws != gs || !bytes.Equal(w1, g1[:n]) || g1[n] != 0xA5 {
				t.Fatalf("round %d phase %d decide: %x %d, want %x %d", round, phase, g1, gs, w1, ws)
			}
			ws, gs = RefinePPM24Generic(w2, w1, want, &lv, phase), RefinePPM24(g2[:n], w1, want, &lv, phase)
			if ws != gs || !bytes.Equal(w2, g2[:n]) || g2[n] != 0xA5 {
				t.Fatalf("round %d phase %d refine: %x %d, want %x %d", round, phase, g2, gs, w2, ws)
			}
			if got[8*n] != 0x5A5A {
				t.Fatal("wrote past the end")
			}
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
				MagnitudeCU8(m[:n], src, 2040, 2040)
			}
		})
		b.Run("slice112/"+name, func(b *testing.B) {
			var raw [112]int16
			for b.Loop() {
				SlicePPM24(raw[:], m, 3)
			}
		})
		b.Run("decide112/"+name, func(b *testing.B) {
			var raw [112]int16
			var bits [14]byte
			var lv LevelsPPM24
			for b.Loop() {
				DecidePPM24(bits[:], raw[:], &lv.Mid, 3)
			}
		})
		b.Run("refine112/"+name, func(b *testing.B) {
			var raw [112]int16
			var bits, was [14]byte
			var lv LevelsPPM24
			for b.Loop() {
				RefinePPM24(bits[:], was[:], raw[:], &lv, 3)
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

func TestFitPreamble24_BitIdentical(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 8))
	norm := [8]int32{109, 100, 99, 100, 109}
	eachImpl(t, func(t *testing.T) {
		m := make([]uint16, FitSpan)
		for n := range 3000 {
			for i := range m {
				switch n % 3 {
				case 0: // the extremes must not overflow
					m[i] = Mag8Max * uint16(rng.Uint32()&1)
				default:
					m[i] = uint16(rng.Uint32N(Mag8Max + 1))
				}
			}
			var want, got Fit24
			FitPreamble24Generic(&want, m, &norm)
			FitPreamble24(&got, m, &norm)
			if want != got {
				t.Fatalf("%v:\ngot  %v\nwant %v", m, got, want)
			}
		}
	})
}

func TestEnergy_BitIdentical(t *testing.T) {
	rng := rand.New(rand.NewPCG(9, 10))
	eachImpl(t, func(t *testing.T) {
		for n := range 300 {
			m := make([]uint16, n)
			for i := range m {
				m[i] = Mag8Max - uint16(rng.Uint32N(Mag8Max+1))*uint16(n&1)
			}
			if want, got := EnergyGeneric(m), Energy(m); got != want {
				t.Fatalf("n=%d: %d, want %d", n, got, want)
			}
		}
	})
}
