package dsp

import (
	"math"
	"testing"
)

// runChunked feeds x through process in irregular pieces with a small output
// window, exercising the "dst full" path, and returns every output.
func runChunked(process func(dst, src []complex64) (int, int), x []complex64, total int) []complex64 {
	out := make([]complex64, total+16)
	got := 0
	for off, step := 0, 5; off < len(x); step = step*7%913 + 1 {
		no, ni := process(out[got:min(got+step%37+1, len(out))], x[off:min(off+step, len(x))])
		got += no
		off += ni
	}
	return out[:got]
}

func TestRational_ToneAndExactCount(t *testing.T) {
	const fin = 48000.0
	r, err := NewRational(2, 3, DefaultResamplerSpec) // 48 k → 32 k
	if err != nil {
		t.Fatal(err)
	}
	if l, m := r.Factors(); l != 2 || m != 3 {
		t.Fatal("factors")
	}
	x := tone(30000, 3000/fin, 0.5)
	want := r.OutputsFor(len(x))
	if want != 20000 {
		t.Fatalf("OutputsFor=%d", want)
	}
	y := make([]complex64, want)
	no, ni := r.Process(y, x)
	if no != want || ni != len(x) {
		t.Fatalf("no=%d ni=%d", no, ni)
	}
	tail := y[2000:]
	if a := toneAmp(tail, 3000/32000.0); math.Abs(a-0.5) > 0.005 {
		t.Fatalf("tone %g", a)
	}
	// A tone above the output Nyquist (17 kHz > 16 kHz) is rejected.
	r.Reset()
	alias := tone(30000, 20000/fin, 0.5)
	r.Process(y, alias)
	if a := toneAmp(y[2000:], (20000-32000)/32000.0); db(a/0.5) > -55 {
		t.Fatalf("alias %0.1f dB", db(a/0.5))
	}
}

func TestRational_ChunkedEqualsOneShot(t *testing.T) {
	x := noise(20000, 6)
	a, _ := NewRational(3, 7, DefaultResamplerSpec)
	one := make([]complex64, a.OutputsFor(len(x)))
	a.Process(one, x)
	b, _ := NewRational(3, 7, DefaultResamplerSpec)
	got := runChunked(b.Process, x, len(one))
	if len(got) != len(one) || maxAbsDiff(one, got) != 0 {
		t.Fatalf("len %d/%d diff %g", len(got), len(one), maxAbsDiff(one, got[:min(len(got), len(one))]))
	}
}

func TestArbitrary_ToneAliasAndChunking(t *testing.T) {
	const fin, ratio = 16000.0, 0.6875 // 16 k → 11 k
	a, err := NewArbitrary(ratio, DefaultResamplerSpec)
	if err != nil {
		t.Fatal(err)
	}
	x := tone(40000, 1500/fin, 0.5)
	y := make([]complex64, a.OutputsFor(len(x)))
	no, _ := a.Process(y, x)
	if math.Abs(float64(no)-float64(len(x))*ratio) > 2 {
		t.Fatalf("outputs %d", no)
	}
	fout := fin * a.AppliedRatio()
	if amp := toneAmp(y[2000:no], 1500/fout); math.Abs(amp-0.5) > 0.005 {
		t.Fatalf("tone %g", amp)
	}
	a.Reset()
	x = tone(40000, 7000/fin, 0.5) // above 5.5 kHz output Nyquist
	no, _ = a.Process(y, x)
	if amp := toneAmp(y[2000:no], (7000-fout)/fout); db(amp/0.5) > -55 {
		t.Fatalf("alias %.1f dB", db(amp/0.5))
	}
	x = noise(15000, 7)
	p, _ := NewArbitrary(1.37, DefaultResamplerSpec)
	one := make([]complex64, p.OutputsFor(len(x)))
	p.Process(one, x)
	q, _ := NewArbitrary(1.37, DefaultResamplerSpec)
	got := runChunked(q.Process, x, len(one))
	if len(got) != len(one) || maxAbsDiff(one, got) != 0 {
		t.Fatalf("chunked len %d/%d", len(got), len(one))
	}
	if _, err := NewArbitrary(100, DefaultResamplerSpec); err == nil {
		t.Fatal("ratio 100 accepted")
	}
}

func TestResamplers_ZeroAllocs(t *testing.T) {
	r, _ := NewRational(1, 8, DefaultResamplerSpec)
	a, _ := NewArbitrary(0.3, DefaultResamplerSpec)
	x := noise(8192, 8)
	y := make([]complex64, 8192)
	if n := testing.AllocsPerRun(10, func() {
		r.Process(y, x)
		a.Process(y, x)
	}); n != 0 {
		t.Fatalf("allocs=%v", n)
	}
}

// skipper is a resampler that can move its phase without computing.
type skipper interface {
	Process(dst, src []complex64) (int, int)
	Skip(n int) int
	Prime(hist []complex64)
	TapsPerBranch() int
}

// Skipping a stretch, rewinding over its end, priming the history and
// processing that end again gives exactly the outputs of an uninterrupted
// run: the counts during the skip, the replayed outputs and everything after
// (a voice chain skips its resampler while the squelch is shut).
func TestResamplers_SkipRewindPrimeMatchesContinuous(t *testing.T) {
	x := noise(40000, 9)
	mk := map[string]func() skipper{
		"rational-1/2": func() skipper { r, _ := NewRational(1, 2, DefaultResamplerSpec); return r },
		"rational-3/4": func() skipper { r, _ := NewRational(3, 4, DefaultResamplerSpec); return r },
		"rational-5/2": func() skipper { r, _ := NewRational(5, 2, DefaultResamplerSpec); return r },
		"arbitrary":    func() skipper { a, _ := NewArbitrary(8000.0/15625.5, DefaultResamplerSpec); return a },
	}
	for name, f := range mk {
		ref := f()
		full := make([]complex64, 200000)
		nf, _ := ref.Process(full, x)
		full = full[:nf]
		for _, cut := range [][3]int{{1000, 12001, 3000}, {777, 5000, 5000}, {3, 20000, 1500}} {
			a, b, r := cut[0], cut[1], cut[2] // processed, skipped, replayed at the end of the skip
			h := f().TapsPerBranch() + 1
			rs := f()
			out := make([]complex64, 200000)
			n, _ := rs.Process(out, x[:a])
			got := append([]complex64(nil), out[:n]...)
			k := rs.Skip(b)
			back := rs.Skip(-(r - h))
			rs.Prime(x[a+b-r : a+b-r+h])
			n2, _ := rs.Process(out, x[a+b-r+h:a+b])
			if n2 != -back {
				t.Fatalf("%s %v: replay gave %d outputs, rewind said %d", name, cut, n2, -back)
			}
			base := len(got) + k - n2
			for i := range n2 {
				if out[i] != full[base+i] {
					t.Fatalf("%s %v: replayed output %d differs", name, cut, i)
				}
			}
			n3, _ := rs.Process(out, x[a+b:])
			if len(got)+k+n3 != len(full) {
				t.Fatalf("%s %v: %d outputs, want %d", name, cut, len(got)+k+n3, len(full))
			}
			for i := range n3 {
				if out[i] != full[len(got)+k+i] {
					t.Fatalf("%s %v: output %d after the skip differs", name, cut, i)
				}
			}
		}
	}
}

// ProcessReal is Process on real samples: the same outputs (to the rounding
// of another summation order) and counts, whatever the pieces, and
// PrimeReal + Skip rewinds it like Prime + Skip.
func TestRational_ProcessRealMatchesComplex(t *testing.T) {
	for _, f := range [][2]int{{1, 2}, {2, 3}, {8000, 18750}, {3, 1}} {
		rc, err := NewRational(f[0], f[1], DefaultResamplerSpec)
		if err != nil {
			t.Fatal(err)
		}
		rr, _ := NewRational(f[0], f[1], DefaultResamplerSpec)
		x := make([]float32, 5000)
		for i := range x {
			x[i] = float32(math.Sin(float64(i)*0.05) + 0.3*math.Sin(float64(i)*0.71))
		}
		xc := make([]complex64, len(x))
		for i, v := range x {
			xc[i] = complex(v, 0)
		}
		var want []float32
		outC := make([]complex64, 4*len(x))
		for p := xc; len(p) > 0; p = p[min(len(p), 333):] {
			n, _ := rc.Process(outC, p[:min(len(p), 333)])
			for _, v := range outC[:n] {
				want = append(want, real(v))
			}
		}
		var got []float32
		outR := make([]float32, 4*len(x))
		for p := x; len(p) > 0; p = p[min(len(p), 777):] {
			n, _ := rr.ProcessReal(outR, p[:min(len(p), 777)])
			got = append(got, outR[:n]...)
		}
		if len(got) != len(want) {
			t.Fatalf("%v: %d outputs, complex path %d", f, len(got), len(want))
		}
		for i := range got {
			if d := math.Abs(float64(got[i] - want[i])); d > 1e-5 {
				t.Fatalf("%v: output %d differs by %g", f, i, d)
			}
		}
		// Rewind over the last 600 inputs, prime, replay: same outputs.
		k := rr.Skip(-600)
		rr.PrimeReal(x[:len(x)-600])
		n, _ := rr.ProcessReal(outR, x[len(x)-600:])
		if n != -k {
			t.Fatalf("%v: replay gave %d outputs, rewind %d", f, n, -k)
		}
		for i, v := range outR[:n] {
			if v != got[len(got)-n+i] {
				t.Fatalf("%v: replayed output %d differs", f, i)
			}
		}
	}
}
