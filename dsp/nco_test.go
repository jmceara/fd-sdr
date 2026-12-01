package dsp

import (
	"math"
	"math/cmplx"
	"testing"
)

func TestNCO_MovesToneToDC(t *testing.T) {
	const fs, f = 2048000.0, 123456.0
	x := tone(100000, f/fs, 0.5)
	n, err := NewNCO(fs, -f)
	if err != nil {
		t.Fatal(err)
	}
	y := make([]complex64, len(x))
	for off := 0; off < len(x); off += 777 {
		end := min(off+777, len(x))
		n.Process(y[off:end], x[off:end])
	}
	for k, v := range y {
		if math.Abs(cmplx.Abs(complex128(v))-0.5) > 1e-5 || math.Abs(float64(imag(v))) > 1e-4 {
			t.Fatalf("k=%d got %v", k, v)
		}
	}
	if math.Abs(n.AppliedShift()+f) > 1e-9 {
		t.Fatalf("applied %v", n.AppliedShift())
	}
}

func TestNCO_PhaseExactAndContinuousAcrossShift(t *testing.T) {
	n, _ := NewNCO(16000, 1000)
	buf := make([]complex64, 1000)
	for range 10000 {
		n.Process(buf, buf)
	}
	inc := increment64(1000, 16000)
	if n.Phase() != inc*10_000_000 {
		t.Fatal("phase accumulator drifted")
	}
	before := n.Phase()
	if err := n.SetShift(-2000); err != nil || n.Phase() != before {
		t.Fatal("SetShift must keep the phase")
	}
	if n.SetShift(9000) == nil {
		t.Fatal("beyond Nyquist accepted")
	}
	n.Reset()
	if n.Phase() != 0 {
		t.Fatal("reset")
	}
}

func TestDCBlocker_RemovesOffsetKeepsTone(t *testing.T) {
	const fs = 48000.0
	d, err := NewDCBlocker(fs, 0.01)
	if err != nil {
		t.Fatal(err)
	}
	x := tone(48000, 1000/fs, 0.1)
	for i := range x {
		x[i] += complex(0.3, -0.2)
	}
	y := make([]complex64, len(x))
	d.Process(y, x)
	tail := y[24000:]
	if dc := toneAmp(tail, 0); dc > 1e-4 {
		t.Fatalf("residual DC %g", dc)
	}
	if a := toneAmp(tail, 1000/fs); math.Abs(a-0.1) > 0.002 {
		t.Fatalf("tone amplitude %g", a)
	}
	if d.ResponseMagnitude(0) != 0 || d.ResponseMagnitude(1000) < 0.98 {
		t.Fatal("response")
	}
	if i, q := d.DC(); math.Abs(i-0.3) > 0.01 || math.Abs(q+0.2) > 0.01 {
		t.Fatalf("DC estimate %v %v", i, q)
	}
	if _, err := NewDCBlocker(fs, 1/fs/2); err == nil {
		t.Fatal("tau shorter than a sample accepted")
	}
}

func TestNCODC_ZeroAllocs(t *testing.T) {
	n, _ := NewNCO(2048000, 5000)
	d, _ := NewDCBlocker(2048000, 0.05)
	x := noise(8192, 5)
	if a := testing.AllocsPerRun(10, func() {
		n.Process(x, x)
		d.Process(x, x)
	}); a != 0 {
		t.Fatalf("allocs=%v", a)
	}
}
