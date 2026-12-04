package channelizer

import (
	"math"
	"math/rand/v2"
	"testing"

	"git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"
)

// fullFFT turns a fresh bank into the unpruned one (one N-point FFT per hop).
func fullFFT(b *Bank) {
	b.split, b.colIn, b.colZ = 0, nil, nil
	b.input = make([]complex64, b.cfg.FFTSize)
}

// The pruned forward FFT (16 column FFTs + the radix-16 step for the bins in
// use) is the same transform as the full one: channel outputs and Bins agree
// to rounding (≤ −100 dB), at both airband rates, for channels near DC, near
// the band edges and wrapping past bin 0.
func TestPrunedBankMatchesFullFFT(t *testing.T) {
	for _, fs := range []float64{1.024e6, 2.048e6} {
		cfg := DefaultConfig(fs)
		pruned, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if pruned.split == 0 {
			t.Fatalf("fs %v: bank of %d points is not pruned", fs, cfg.FFTSize)
		}
		full, _ := New(cfg)
		fullFFT(full)
		edge := fs/2 - cfg.ChannelRate()/2 - 1000
		offsets := []float64{0, 61, -edge, edge, 675e3 * fs / 2.048e6, -3*cfg.BinHz() + 17, offset833 * fs / 2.048e6}
		outs := make([][2][]complex64, len(offsets))
		for i, off := range offsets {
			if _, err := pruned.AddChannel(ChannelSpec{OffsetHz: off}, collect(&outs[i][0])); err != nil {
				t.Fatal(err)
			}
			if _, err := full.AddChannel(ChannelSpec{OffsetHz: off}, collect(&outs[i][1])); err != nil {
				t.Fatal(err)
			}
		}
		rng := rand.New(rand.NewPCG(3, 4))
		x := make([]complex64, 3*cfg.FFTSize+777)
		for i := range x {
			x[i] = complex(float32(rng.NormFloat64()*0.1), float32(rng.NormFloat64()*0.1))
		}
		add(x, tone(len(x), fs, offsets[4]+900, 0.5))
		for p := x; len(p) > 0; p = p[min(len(p), 1000):] { // odd pieces: hops fall inside a call
			pruned.Process(p[:min(len(p), 1000)])
			full.Process(p[:min(len(p), 1000)])
		}
		for i, o := range outs {
			if len(o[0]) == 0 || len(o[0]) != len(o[1]) {
				t.Fatalf("fs %v ch %d: %d vs %d samples", fs, i, len(o[0]), len(o[1]))
			}
			if d := relDB(o[0], o[1]); d > -100 {
				t.Errorf("fs %v offset %v: pruned differs from full by %.1f dB", fs, offsets[i], d)
			}
		}
		if d := relDB(pruned.Bins(), full.Bins()); d > -100 {
			t.Errorf("fs %v: Bins differ by %.1f dB", fs, d)
		}
		// BinsRange: bands anywhere, across the column wrap and the end of
		// the spectrum, on both banks.
		nb := len(full.Bins())
		for _, band := range [][2]int{{0, 17}, {pruned.colN - 5, 40}, {nb - 9, 23}, {-12, 30}, {777, 1}} {
			for _, b := range []*Bank{pruned, full} {
				got := make([]complex64, band[1])
				b.BinsRange(got, band[0])
				want := make([]complex64, band[1])
				for i := range want {
					want[i] = full.Bins()[((band[0]+i)%nb+nb)%nb]
				}
				if d := relDB(got, want); d > -100 {
					t.Errorf("fs %v: BinsRange(%v) differs by %.1f dB", fs, band, d)
				}
			}
		}
	}
}

// relDB is the error power of a against b, relative to b, in dB.
func relDB(a, b []complex64) float64 {
	var e, s float64
	for i := range b {
		d := a[i] - b[i]
		e += float64(real(d)*real(d) + imag(d)*imag(d))
		s += float64(real(b[i])*real(b[i]) + imag(b[i])*imag(b[i]))
	}
	return 10 * math.Log10(max(e, 1e-300)/s)
}

// ProcessCU8 (bytes converted on the way in, straight into the columns of a
// pruned bank) gives the bank the same input as converting with
// simd.CU8Affine and calling Process: same channel outputs and moments, on
// both banks, with pieces that start off a row and cross hops.
func TestProcessCU8MatchesConvertThenProcess(t *testing.T) {
	k := [5]float32{1 / 127.5, -1.01, 1.03 / 127.5, 0.02 / 127.5, -1.04}
	for _, fs := range []float64{1.024e6, 2.048e6} {
		cfg := DefaultConfig(fs)
		rng := rand.New(rand.NewPCG(5, 6))
		raw := make([]byte, 2*(3*cfg.FFTSize+777))
		for i := range raw {
			raw[i] = byte(rng.Uint32())
		}
		for _, pruned := range []bool{true, false} {
			var outA, outB []complex64
			a, _ := New(cfg)
			b, _ := New(cfg)
			if !pruned {
				fullFFT(a)
				fullFFT(b)
			}
			if _, err := a.AddChannel(ChannelSpec{OffsetHz: 61e3}, collect(&outA)); err != nil {
				t.Fatal(err)
			}
			if _, err := b.AddChannel(ChannelSpec{OffsetHz: 61e3}, collect(&outB)); err != nil {
				t.Fatal(err)
			}
			var mA, mB [5]float64
			for off, piece := 0, 0; off < len(raw)/2; off += piece {
				piece = min(len(raw)/2-off, 1000+37*(off%7))
				src := raw[2*off : 2*(off+piece)]
				x := make([]complex64, piece)
				t1 := simd.CU8Affine(x, src, k)
				a.Process(x)
				t2 := b.ProcessCU8(src, k)
				for j := range mA {
					mA[j] += t1[j]
					mB[j] += t2[j]
				}
			}
			if mA != mB {
				t.Fatalf("fs %v pruned %v: moments %v, want %v", fs, pruned, mB, mA)
			}
			if len(outA) == 0 || len(outA) != len(outB) {
				t.Fatalf("fs %v pruned %v: %d and %d outputs", fs, pruned, len(outA), len(outB))
			}
			if d := relDB(outB, outA); d > -100 {
				t.Errorf("fs %v pruned %v: outputs differ by %.1f dB", fs, pruned, d)
			}
		}
	}
}

// With SetMomentShare the channel outputs are the same bits as without (the
// conversion is the same), and the moments, measured on a share of each
// call and scaled, give the means and variances of a stationary stream.
func TestProcessCU8MomentShare(t *testing.T) {
	k := [5]float32{1 / 127.5, -1.01, 1.03 / 127.5, 0.02 / 127.5, -1.04}
	for _, fs := range []float64{1.024e6, 2.048e6} {
		cfg := DefaultConfig(fs)
		rng := rand.New(rand.NewPCG(7, 8))
		raw := make([]byte, 2*(6*cfg.FFTSize+777))
		for i := range raw {
			raw[i] = byte(100 + rng.IntN(40)) // I and Q uniform on 100..139
		}
		for _, pruned := range []bool{true, false} {
			var outA, outB []complex64
			a, _ := New(cfg)
			b, _ := New(cfg)
			if !pruned {
				fullFFT(a)
				fullFFT(b)
			}
			b.SetMomentShare(8)
			if _, err := a.AddChannel(ChannelSpec{OffsetHz: 61e3}, collect(&outA)); err != nil {
				t.Fatal(err)
			}
			if _, err := b.AddChannel(ChannelSpec{OffsetHz: 61e3}, collect(&outB)); err != nil {
				t.Fatal(err)
			}
			for off, piece := 0, 0; off < len(raw)/2; off += piece {
				piece = min(len(raw)/2-off, 20000+37*(off%7))
				src := raw[2*off : 2*(off+piece)]
				mA := a.ProcessCU8(src, k)
				mB := b.ProcessCU8(src, k)
				n := float64(piece)
				meanA, meanB := mA[0]/n, mB[0]/n
				varA, varB := mA[2]/n-meanA*meanA, mB[2]/n-meanB*meanB
				if math.Abs(meanA-meanB) > 1.5 || math.Abs(varA-varB)/varA > 0.15 { // ≈ 6σ for 1/8 of a piece
					t.Fatalf("fs %v pruned %v piece %d: mean %.3f/%.3f var %.2f/%.2f", fs, pruned, piece,
						meanB, meanA, varB, varA)
				}
			}
			if len(outA) == 0 || len(outA) != len(outB) {
				t.Fatalf("fs %v pruned %v: %d and %d outputs", fs, pruned, len(outA), len(outB))
			}
			for i := range outA {
				if outA[i] != outB[i] {
					t.Fatalf("fs %v pruned %v: output %d %v, want %v", fs, pruned, i, outB[i], outA[i])
				}
			}
		}
	}
}

// A bin-aligned channel takes its block rotation from a pre-rotated copy of
// the response instead of rotating the output: same samples as the output
// rotation, to rounding, for channels whose block phase walks through every
// value, both banks fed the same pieces.
func TestAlignedChannelPreRotatedMatchesRotate(t *testing.T) {
	for _, fs := range []float64{1.024e6, 2.048e6} {
		cfg := DefaultConfig(fs)
		a, _ := New(cfg)
		b, _ := New(cfg)
		offsets := []float64{675e3 * fs / 2.048e6, -3 * cfg.BinHz(), 17 * cfg.BinHz(), cfg.BinHz()}
		outs := make([][2][]complex64, len(offsets))
		for i, off := range offsets {
			ca, err := a.AddChannel(ChannelSpec{OffsetHz: off}, collect(&outs[i][0]))
			if err != nil {
				t.Fatal(err)
			}
			if ca.hRot == nil {
				t.Fatalf("fs %v offset %v: bin-aligned channel has no pre-rotated response", fs, off)
			}
			cb, _ := b.AddChannel(ChannelSpec{OffsetHz: off}, collect(&outs[i][1]))
			cb.hRot = nil
		}
		rng := rand.New(rand.NewPCG(5, 6))
		x := make([]complex64, 20*cfg.Hop()+333)
		for i := range x {
			x[i] = complex(float32(rng.NormFloat64()*0.1), float32(rng.NormFloat64()*0.1))
		}
		add(x, tone(len(x), fs, offsets[0]+900, 0.5))
		a.Process(x)
		b.Process(x)
		for i, o := range outs {
			if len(o[0]) == 0 || len(o[0]) != len(o[1]) {
				t.Fatalf("fs %v ch %d: %d vs %d samples", fs, i, len(o[0]), len(o[1]))
			}
			if d := relDB(o[0], o[1]); d > -100 {
				t.Errorf("fs %v offset %v: pre-rotated differs by %.1f dB", fs, offsets[i], d)
			}
		}
	}
}

// An off-grid channel keeps the output rotation (its residual NCO changes the
// phase sample by sample).
func TestOffGridChannelHasNoPreRotation(t *testing.T) {
	bank := newBank(t, 2.048e6)
	ch, err := bank.AddChannel(ChannelSpec{OffsetHz: offset833}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ch.hRot != nil {
		t.Fatal("off-grid channel got a pre-rotated response")
	}
}

// BinsBands gives every band the bins BinsRange gives it, in whatever order
// it visits them, and leaves the bands sorted for the next call.
func TestBinsBandsMatchesBinsRange(t *testing.T) {
	for _, fs := range []float64{1.024e6, 2.048e6} {
		cfg := DefaultConfig(fs)
		b, _ := New(cfg)
		rng := rand.New(rand.NewPCG(9, 10))
		x := make([]complex64, cfg.FFTSize+999)
		for i := range x {
			x[i] = complex(rng.Float32()-0.5, rng.Float32()-0.5)
		}
		b.Process(x)
		n := cfg.FFTSize
		var bands []Band
		for k := 37; k+17 <= n; k += 533 {
			bands = append(bands, Band{K0: k, N: 17})
		}
		got, want := make([]complex64, n), make([]complex64, n)
		for _, x := range bands {
			b.BinsRange(want[x.K0:x.K0+x.N], x.K0)
		}
		b.BinsBands(got, bands)
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("fs %v bin %d: %v, want %v", fs, i, got[i], want[i])
			}
		}
		clear(got)
		b.BinsBands(got, bands) // already sorted
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("fs %v second call bin %d: %v, want %v", fs, i, got[i], want[i])
			}
		}
	}
}
