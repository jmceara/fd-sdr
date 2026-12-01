package dsp

import (
	"math"
	"testing"

	"git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"
)

var testSpec = LowpassSpec{SampleRate: 48000, PassbandHz: 4000, TransitionHz: 2000, AttenuationDB: 60}

func TestLowpass_MeetsSpecification(t *testing.T) {
	taps, err := Lowpass(testSpec)
	if err != nil {
		t.Fatal(err)
	}
	if len(taps)%2 != 1 {
		t.Fatalf("even length %d", len(taps))
	}
	for i := range taps {
		if taps[i] != taps[len(taps)-1-i] {
			t.Fatal("not symmetric")
		}
	}
	for f := 0.0; f <= 4000; f += 100 {
		if r := ResponseDB(taps, f/48000); math.Abs(r) > 0.05 {
			t.Fatalf("passband %v Hz: %.3f dB", f, r)
		}
	}
	for f := 6000.0; f <= 24000; f += 50 {
		if r := ResponseDB(taps, f/48000); r > -60 {
			t.Fatalf("stopband %v Hz: %.1f dB", f, r)
		}
	}
}

func TestLowpass_RejectsBadSpecs(t *testing.T) {
	bad := []LowpassSpec{
		{SampleRate: 0, PassbandHz: 1, TransitionHz: 1, AttenuationDB: 60},
		{SampleRate: 100, PassbandHz: 40, TransitionHz: 20, AttenuationDB: 60},
		{SampleRate: 100, PassbandHz: 10, TransitionHz: 10, AttenuationDB: 10},
		{SampleRate: 1e6, PassbandHz: 10, TransitionHz: 1, AttenuationDB: 60}, // too many taps
	}
	for i, s := range bad {
		if _, err := Lowpass(s); err == nil {
			t.Errorf("spec %d accepted", i)
		}
	}
	if KaiserBeta(10) != 0 || KaiserTaps(60, 0.1)%2 != 1 {
		t.Fatal("kaiser helpers")
	}
}

func TestFIR_ImpulseResponseIsTaps(t *testing.T) {
	taps := []float32{0.1, -0.2, 0.3, 0.4, 0.5}
	f, _ := NewFIR(taps)
	in := make([]complex64, 8)
	in[0] = complex(1, -1)
	out := make([]complex64, 8)
	f.Process(out, in)
	for k := range taps {
		if out[k] != complex(taps[k], -taps[k]) {
			t.Fatalf("k=%d got %v", k, out[k])
		}
	}
	if out[5] != 0 || f.Taps() != 5 {
		t.Fatal("tail must be zero")
	}
}

func TestFIR_StreamingEqualsOneShot(t *testing.T) {
	taps, _ := Lowpass(testSpec)
	x := noise(5000, 1)
	a, _ := NewFIR(taps)
	one := make([]complex64, len(x))
	a.Process(one, x)
	b, _ := NewFIR(taps)
	got := make([]complex64, len(x))
	for off, step := 0, 1; off < len(x); off, step = off+step, step*3%1999+1 {
		end := min(off+step, len(x))
		b.Process(got[off:end], x[off:end])
	}
	if d := maxAbsDiff(one, got); d != 0 {
		t.Fatalf("streaming differs by %g", d)
	}
}

func TestFIRDecimator_KeepsEveryMthOutput(t *testing.T) {
	taps, _ := Lowpass(testSpec)
	x := noise(4321, 2)
	full, _ := NewFIR(taps)
	ref := make([]complex64, len(x))
	full.Process(ref, x)
	for _, m := range []int{1, 3, 6} {
		d, _ := NewFIRDecimator(taps, m)
		out := make([]complex64, d.OutputsFor(len(x)))
		got := 0
		for off := 0; off < len(x); {
			// Small destinations force the truncation path.
			no, ni := d.Process(out[got:min(got+7, len(out))], x[off:min(off+500, len(x))])
			got += no
			off += ni
		}
		if got != (len(x)+m-1)/m {
			t.Fatalf("m=%d outputs %d", m, got)
		}
		for k := range got {
			if out[k] != ref[k*m] {
				t.Fatalf("m=%d k=%d", m, k)
			}
		}
	}
}

func TestFilters_ZeroAllocs(t *testing.T) {
	taps, _ := Lowpass(testSpec)
	x := noise(4096, 3)
	y := make([]complex64, 4096)
	f, _ := NewFIR(taps)
	d, _ := NewFIRDecimator(taps, 4)
	if a := testing.AllocsPerRun(10, func() {
		f.Process(y, x)
		d.Process(y, x)
	}); a != 0 {
		t.Fatalf("allocs=%v", a)
	}
}

func BenchmarkFIR_64taps(b *testing.B) {
	taps := make([]float32, 64)
	for i := range taps {
		taps[i] = float32(i) / 64
	}
	f, _ := NewFIR(taps)
	x := noise(16384, 4)
	y := make([]complex64, len(x))
	prev := simd.Impl()
	defer simd.SetImpl(prev)
	for _, impl := range simd.Impls() {
		simd.SetImpl(impl)
		b.Run(impl, func(b *testing.B) {
			b.SetBytes(int64(len(x)) * 8)
			for b.Loop() {
				f.Process(y, x)
			}
		})
	}
}
