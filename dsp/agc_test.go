package dsp

import (
	"math"
	"testing"
)

func TestAGC_ReachesTargetWithinBounds(t *testing.T) {
	const fs = 16000.0
	g, err := NewAGC(fs, AGCConfig{Target: 0.5, AttackS: 0.005, DecayS: 0.05, MinGain: 0.01, MaxGain: 1000})
	if err != nil {
		t.Fatal(err)
	}
	x := tone(16000, 0.05, 0.01)
	y := make([]complex64, len(x))
	for off := 0; off < len(x); off += 333 {
		end := min(off+333, len(x))
		g.Process(y[off:end], x[off:end])
	}
	if a := toneAmp(y[8000:], 0.05); math.Abs(a-0.5) > 0.01 {
		t.Fatalf("output amplitude %g", a)
	}
	if math.Abs(float64(g.Gain())-50) > 1 {
		t.Fatalf("gain %v", g.Gain())
	}
	// A very weak signal is held at MaxGain.
	g2, _ := NewAGC(fs, AGCConfig{Target: 1, AttackS: 0.01, DecayS: 0.01, MinGain: 1, MaxGain: 10})
	g2.Process(y, tone(4000, 0.1, 1e-4))
	if g2.Gain() != 10 {
		t.Fatalf("max gain %v", g2.Gain())
	}
	if _, err := NewAGC(fs, AGCConfig{Target: 2, AttackS: 1, DecayS: 1, MinGain: 1, MaxGain: 1}); err == nil {
		t.Fatal("target > 1 accepted")
	}
}

func TestAGC_SplitInvariant(t *testing.T) {
	x := noise(5000, 9)
	a, _ := NewAGC(16000, DefaultAGCConfig)
	b, _ := NewAGC(16000, DefaultAGCConfig)
	one := make([]complex64, len(x))
	a.Process(one, x)
	got := make([]complex64, len(x))
	for off, s := 0, 1; off < len(x); off, s = off+s, s%13+1 {
		end := min(off+s, len(x))
		b.Process(got[off:end], x[off:end])
	}
	if maxAbsDiff(one, got) != 0 {
		t.Fatal("AGC output depends on the split")
	}
	if n := testing.AllocsPerRun(10, func() { a.Process(got, x) }); n != 0 {
		t.Fatalf("allocs=%v", n)
	}
}

func TestWindow_CoefficientsAndGains(t *testing.T) {
	for _, w := range []Window{WindowRectangular, WindowHann, WindowBlackmanHarris} {
		c := w.Coefficients(1024)
		var s float64
		for _, v := range c {
			s += float64(v)
		}
		if math.Abs(s/1024-w.CoherentGain()) > 1e-6 {
			t.Fatalf("%v mean %g", w, s/1024)
		}
		if p, ok := ParseWindow(w.String()); !ok || p != w {
			t.Fatal("parse")
		}
	}
	if math.Abs(WindowHann.ENBW()-1.5) > 1e-12 {
		t.Fatal("hann ENBW")
	}
}
