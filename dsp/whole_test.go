package dsp

import (
	"math"
	"math/cmplx"
	"testing"
)

func TestResample_KeepsTheTimeOfATone(t *testing.T) {
	spec := ResamplerSpec{AttenuationDB: 80, PassbandFraction: 0.9}
	for _, rates := range [][2]int{{48000, 8000}, {8000, 12000}, {44100, 8000}, {11025, 8000}, {46094, 8000}, {8000, 48000}, {12001, 8000}, {8184, 8000}} {
		from, to := rates[0], rates[1]
		f, seconds := 1000.0, 2
		in := make([]float32, seconds*from)
		for i := range in {
			in[i] = float32(0.5 * math.Sin(2*math.Pi*f*float64(i)/float64(from)+1))
		}
		out, err := Resample(in, from, to, spec)
		if err != nil {
			t.Fatal(err)
		}
		if len(out) != seconds*to {
			t.Fatalf("%d to %d: %d samples", from, to, len(out))
		}
		var worst float64
		for i := to / 10; i < len(out)-to/10; i++ {
			worst = max(worst, math.Abs(float64(out[i])-0.5*math.Sin(2*math.Pi*f*float64(i)/float64(to)+1)))
		}
		t.Logf("%d to %d: %.1f dB", from, to, db(worst/0.5))
		if db(worst/0.5) > -60 {
			t.Errorf("%d to %d: error of %.1f dB", from, to, db(worst/0.5))
		}
	}
}

func TestResample_Edges(t *testing.T) {
	if _, err := Resample(nil, 48000, 8000, ResamplerSpec{AttenuationDB: 60, PassbandFraction: 1}); err == nil {
		t.Error("a filter without a transition was accepted")
	}
	if _, err := Resample(nil, 0, 8000, DefaultResamplerSpec); err == nil {
		t.Error("a rate of zero was accepted")
	}
	for _, n := range []int{0, 1, 5, 1023, 5000} {
		for _, from := range []int{8000, 48000, 46094} {
			out, err := Resample(make([]float32, n), from, 8000, DefaultResamplerSpec)
			if err != nil || len(out) != n*8000/from {
				t.Errorf("%d samples from %d: %d, %v", n, from, len(out), err)
			}
		}
	}
	// What is beyond the band of the new rate goes away.
	in := make([]float32, 48000)
	for i := range in {
		in[i] = float32(math.Sin(2 * math.Pi * 5000 * float64(i) / 48000))
	}
	out, err := Resample(in, 48000, 8000, ResamplerSpec{AttenuationDB: 80, PassbandFraction: 0.9})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1000; i < len(out)-1000; i++ {
		if math.Abs(float64(out[i])) > 1e-3 {
			t.Fatalf("sample %d is %v", i, out[i])
		}
	}
}

func TestShift_AgreesWithNCO(t *testing.T) {
	const rate, shift = 8000.0, -731.3
	x := noise(5000, 3)
	wide := make([]complex128, len(x))
	for i, v := range x {
		wide[i] = complex128(v)
	}
	Shift(wide, shift/rate)
	n, err := NewNCO(rate, shift)
	if err != nil {
		t.Fatal(err)
	}
	n.Process(x, x)
	for i, v := range wide {
		if cmplx.Abs(v-complex128(x[i])) > 1e-6 {
			t.Fatalf("sample %d: %v and %v", i, v, x[i])
		}
	}
	last := len(x) - 1
	if want := cmplx.Rect(1, 2*math.Pi*math.Mod(shift/rate*float64(last), 1)); cmplx.Abs(wide[last]/complex128(noise(5000, 3)[last])-want) > 1e-11 {
		t.Error("the phase drifts")
	}
}

func TestDiscriminator(t *testing.T) {
	const rate, deviation = 48000.0, 5000.0
	d, err := NewDiscriminator(rate, deviation)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []float64{-5000, -1200, 0, 2500, 5000} {
		d.Reset()
		x := tone(1000, f/rate, 0.01)
		y := make([]float32, len(x))
		if n := d.Process(y[:300], x) + d.Process(y[300:], x[300:]); n != len(x) {
			t.Fatalf("%d samples", n)
		}
		for i, v := range y[1:] {
			if math.Abs(float64(v)-f/deviation) > 1e-5 {
				t.Fatalf("%v Hz, sample %d: %v", f, i, v)
			}
		}
	}
	for _, bad := range [][2]float64{{0, 5000}, {48000, 0}, {8000, 4000}, {math.Inf(1), 5000}, {math.NaN(), 1}} {
		if _, err := NewDiscriminator(bad[0], bad[1]); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func TestWindow_Midpoint(t *testing.T) {
	for _, w := range []Window{WindowRectangular, WindowHann, WindowBlackmanHarris} {
		const n = 64
		x, twice := w.Midpoint(n), w.Coefficients(2*n)
		sum := 0.0
		for i, v := range x {
			if math.Abs(v-x[n-1-i]) > 1e-15 || math.Abs(v-float64(twice[2*i+1])) > 1e-7 {
				t.Fatalf("%v, sample %d: %v", w, i, v)
			}
			sum += v
		}
		if math.Abs(sum/n-w.CoherentGain()) > 1e-14 {
			t.Errorf("%v: mean of %v", w, sum/n)
		}
	}
}
