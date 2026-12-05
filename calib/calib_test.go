package calib

import (
	"errors"
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

// shiftedStream is a dongle whose reference is off by errPPM, tuned to centreHz: an AM carrier at
// nominalHz (plus an interferer 25 kHz away and noise) appears at nominalHz·(1+errPPM/1e6) − centre.
func shiftedStream(rate float64, n int, centreHz, nominalHz, errPPM float64, seed uint64) []complex64 {
	rng := rand.New(rand.NewPCG(seed, 7))
	off := nominalHz*(1+errPPM/1e6) - centreHz
	other := off + 25_000
	x := make([]complex64, n)
	for i := range x {
		t := float64(i) / rate
		env := 0.2 * (1 + 0.6*math.Sin(2*math.Pi*700*t))
		s, c := math.Sincos(2 * math.Pi * off * t)
		s2, c2 := math.Sincos(2*math.Pi*other*t + 1)
		x[i] = complex(float32(env*c+0.3*c2+rng.NormFloat64()*0.05), float32(env*s+0.3*s2+rng.NormFloat64()*0.05))
	}
	return x
}

// TestCapture_EstimatesShiftedCarrierWithinFifthOfPPM is the acceptance test: a carrier of known frequency received
// by a dongle that is off by a few ppm is measured to better than 0.2 ppm, and the correction moves the other way.
func TestCapture_EstimatesShiftedCarrierWithinFifthOfPPM(t *testing.T) {
	for _, tc := range []struct {
		rate, centre, nominal, errPPM float64
	}{
		{2_048_000, 127_000_000, 127_250_000, 3.7},
		{2_048_000, 118_500_000, 118_050_000, -12.4},
		{256_000, 132_000_000, 132_080_000, 41.0},
		{2_400_000, 121_000_000, 120_600_000, 0.15},
	} {
		x := shiftedStream(tc.rate, int(tc.rate*1.1), tc.centre, tc.nominal, tc.errPPM, uint64(tc.errPPM*100))
		c, err := NewCapture(tc.rate, tc.nominal-tc.centre)
		if err != nil {
			t.Fatal(err)
		}
		full := false
		for off := 0; off < len(x) && !full; off += 16384 {
			full = c.Push(x[off:min(off+16384, len(x))])
		}
		if !full || !c.Full() || len(c.Samples()) != CaptureLen {
			t.Fatalf("capture not full: %d samples", len(c.Samples()))
		}
		car, err := FindCarrier(c.Samples(), c.Rate(), DefaultSpanHz)
		if err != nil {
			t.Fatalf("%+v: %v", tc, err)
		}
		got := ErrorPPM(tc.nominal+car.OffsetHz, tc.nominal)
		if math.Abs(got-tc.errPPM) >= 0.2 {
			t.Errorf("%+v: estimated %.3f ppm (offset %.1f Hz, snr %.1f dB)", tc, got, car.OffsetHz, car.SNRDB)
		}
		if math.Abs(got-tc.errPPM) >= 0.05 {
			t.Logf("%+v: estimated %.3f ppm", tc, got)
		}
		if corr := Correction(5, got); math.Abs(corr-(5-tc.errPPM)) > 0.2 {
			t.Errorf("correction %.2f", corr)
		}
	}
}

func TestFindCarrier_NoiseOnlyIsNoCarrier(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	x := make([]complex64, CaptureLen)
	for i := range x {
		x[i] = complex(float32(rng.NormFloat64()), float32(rng.NormFloat64()))
	}
	if _, err := FindCarrier(x, 64_000, DefaultSpanHz); !errors.Is(err, ErrNoCarrier) {
		t.Fatalf("err %v", err)
	}
	if _, err := FindCarrier(x[:100], 64_000, DefaultSpanHz); !errors.Is(err, ErrParam) {
		t.Fatalf("short input: %v", err)
	}
	if _, err := NewCapture(2_048_000, 2_000_000); !errors.Is(err, ErrParam) {
		t.Fatalf("offset outside the band: %v", err)
	}
}

func TestErrorPPM(t *testing.T) {
	if v := ErrorPPM(120_000_120, 120_000_000); math.Abs(v-1) > 1e-9 {
		t.Fatal(v)
	}
	if v := ErrorPPM(1, 0); v != 0 {
		t.Fatal(v)
	}
}

func TestPulsePair_MeasuresCarrierOffsetAcrossCalls(t *testing.T) {
	const rate = 16_000.0
	var p PulsePair
	rng := rand.New(rand.NewPCG(1, 1))
	for blk := 0; blk < 20; blk++ {
		x := make([]complex64, 800)
		for i := range x {
			n := float64(blk*800 + i)
			env := 1 + 0.8*math.Sin(2*math.Pi*900*n/rate)
			s, c := math.Sincos(2 * math.Pi * 123.0 * n / rate)
			x[i] = complex(float32(env*c+rng.NormFloat64()*0.3), float32(env*s+rng.NormFloat64()*0.3))
		}
		p.Add(x)
	}
	if got := p.OffsetHz(rate); math.Abs(got-123) > 2 {
		t.Fatalf("offset %.2f Hz", got)
	}
	if p.Samples() != 20*800-1 {
		t.Fatalf("samples %d", p.Samples())
	}
	p.Reset()
	if p.Samples() != 0 || p.OffsetHz(rate) != 0 {
		t.Fatal("reset")
	}
}

func TestDrift_FollowsSlowlyWithinSlewLimit(t *testing.T) {
	d := NewDrift(DriftConfig{})
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if d.Estimate(t0) != 0 {
		t.Fatal("estimate without evidence")
	}
	// A receiver 3 ppm high, heard through 10 s transmissions every minute for two days.
	var tm time.Time
	maxStep := 0.0
	prev := 0.0
	for i := 0; i < 2*24*60; i++ {
		tm = t0.Add(time.Duration(i) * time.Minute)
		if !d.Observe(tm, 3+0.5*math.Sin(float64(i)), 10*time.Second, 30) {
			t.Fatalf("observation %d rejected", i)
		}
		est := d.Estimate(tm)
		maxStep = max(maxStep, math.Abs(est-prev))
		prev = est
	}
	// 2 ppm/day, one minute apart
	if lim := 2.0/(24*60) + 1e-12; maxStep > lim {
		t.Errorf("estimate moved %.6f ppm in a minute (limit %.6f)", maxStep, lim)
	}
	if est := d.Estimate(tm); math.Abs(est-3) > 0.3 {
		t.Errorf("after two days the estimate is %.2f ppm, want about 3", est)
	}
	if f := d.Filtered(); math.Abs(f-3) > 0.3 {
		t.Errorf("filter %.2f", f)
	}
	// An odd transmitter 20 ppm off is ignored; a weak one does not count.
	if d.Observe(tm, 23, 10*time.Second, 30) {
		t.Error("outlier used")
	}
	if d.Observe(tm, 3, 10*time.Second, 5) {
		t.Error("weak carrier used")
	}
	if u, r := d.Observations(); u != 2*24*60 || r != 1 {
		t.Errorf("observations %d/%d", u, r)
	}
	// The caller applies a correction of −3 ppm: the residual reads 3 lower.
	d.Shift(-3)
	if est := d.Estimate(tm); math.Abs(est) > 0.3 {
		t.Errorf("after the shift %.2f", est)
	}
}
