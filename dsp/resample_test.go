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
