package txkit

import (
	"errors"
	"io"
	"math"
	"math/cmplx"
	"testing"
	"time"
)

func drain(t *testing.T, fill func([]complex64) (int, error), limit int) []complex64 {
	t.Helper()
	var all []complex64
	buf := make([]complex64, 1000)
	for len(all) < limit {
		n, err := fill(buf)
		all = append(all, buf[:n]...)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
			return all
		}
	}
	t.Fatal("did not end")
	return nil
}

// instFreq returns the instantaneous frequency (Hz) between samples i and i+1.
func instFreq(x []complex64, i, rate int) float64 {
	d := cmplx.Phase(complex128(x[i+1]) * cmplx.Conj(complex128(x[i])))
	return d * float64(rate) / twoPi
}

func TestToneFrequencyAndLevel(t *testing.T) {
	const rate = 48000
	x := drain(t, (&Tone{OffsetHz: 1500, Amp: 0.4, Rate: rate, Duration: 100 * time.Millisecond}).Fill, 1<<20)
	if len(x) != 4800 {
		t.Fatalf("%d samples", len(x))
	}
	for i := 0; i < len(x)-1; i += 97 {
		if f := instFreq(x, i, rate); math.Abs(f-1500) > 0.5 {
			t.Fatalf("freq %v at %d", f, i)
		}
		if m := cmplx.Abs(complex128(x[i])); math.Abs(m-0.4) > 1e-5 {
			t.Fatalf("magnitude %v", m)
		}
	}
}

func TestCarrierIsConstant(t *testing.T) {
	x := drain(t, (&Carrier{Amp: 0.3, Rate: 1000, Duration: time.Second}).Fill, 1<<20)
	if len(x) != 1000 || x[0] != complex(0.3, 0) || x[999] != complex(0.3, 0) {
		t.Fatalf("%d %v", len(x), x[0])
	}
}

func TestMorseTable(t *testing.T) {
	if Morse('Q') != "--.-" || Morse('5') != "....." || Morse(' ') != "" {
		t.Fatal("wrong table")
	}
}

// runs returns the lengths of the on and off stretches of the keyed envelope.
func runs(x []complex64, thr float64) (on, off []int) {
	state, n := false, 0
	for i, s := range x {
		v := cmplx.Abs(complex128(s)) > thr
		if i == 0 {
			state = v
		}
		if v == state {
			n++
			continue
		}
		if state {
			on = append(on, n)
		} else {
			off = append(off, n)
		}
		state, n = v, 1
	}
	if state {
		on = append(on, n)
	}
	return
}

func TestCWTimingFollowsPARIS(t *testing.T) {
	const rate = 8000
	c, err := NewCW(CWConfig{Text: "K", WPM: 20, OffsetHz: 700, Amp: 1, Rate: rate}) // -.-
	if err != nil {
		t.Fatal(err)
	}
	dot := 1.2 / 20 * rate // 480 samples
	// dash dot-gap dot... K = dash dot-space dash... -.- : 3+1+1+1+3 = 9 dots
	if want := int(9 * dot); c.Len() != want {
		t.Fatalf("length %d, want %d", c.Len(), want)
	}
	x := drain(t, c.Fill, 1<<20)
	on, off := runs(x, 0.5)
	if len(on) != 3 || len(off) != 3 { // the first off is the rise before the first mark
		t.Fatalf("on %v off %v", on, off)
	}
	// at half amplitude each raised-cosine edge has gone half of the 5 ms (40 samples) rise: the width is the element minus one rise
	for i, want := range []float64{3*dot - 40, dot - 40, 3*dot - 40} {
		if math.Abs(float64(on[i])-want) > 4 {
			t.Errorf("element %d: %d samples, want ~%v", i, on[i], want)
		}
	}
}

func TestCWGapsAndEnvelopeSmooth(t *testing.T) {
	const rate = 8000
	c, err := NewCW(CWConfig{Text: "E E", WPM: 20, OffsetHz: 700, Amp: 0.5, Rate: rate})
	if err != nil {
		t.Fatal(err)
	}
	dot := int(1.2 / 20 * rate)
	if c.Len() != dot+7*dot+dot {
		t.Fatalf("E E is %d samples, want %d", c.Len(), 9*dot)
	}
	x := drain(t, c.Fill, 1<<20)
	if x[0] != 0 || cmplx.Abs(complex128(x[len(x)-1])) > 1e-3 {
		t.Error("the keying starts or ends with a click")
	}
	prev := 0.0
	for _, s := range x {
		m := cmplx.Abs(complex128(s))
		if m > 0.5+1e-6 {
			t.Fatalf("magnitude %v above the amplitude", m)
		}
		if math.Abs(m-prev) > 0.5*0.2 { // no step bigger than 20% of full scale per sample
			t.Fatalf("envelope jumps by %v", math.Abs(m-prev))
		}
		prev = m
	}
}

func TestCWRefusesUnknownCharacterAndBadTiming(t *testing.T) {
	if _, err := NewCW(CWConfig{Text: "CQ #", WPM: 20, Amp: 1, Rate: 8000}); !errors.Is(err, ErrNoMorse) {
		t.Errorf("got %v", err)
	}
	if _, err := NewCW(CWConfig{Text: "E", WPM: 0, Amp: 1, Rate: 8000}); err == nil {
		t.Error("zero speed accepted")
	}
	if _, err := NewCW(CWConfig{Text: "E", WPM: 20, Amp: 1, Rate: 8000, RiseTime: 80 * time.Millisecond}); err == nil {
		t.Error("a rise longer than a dot was accepted")
	}
}

func TestTonesConstantEnvelopeAndSymbolFrequencies(t *testing.T) {
	const rate = 12000
	cfg := TonesConfig{Symbols: []int{0, 3, 7, 1, 5}, BaseHz: 1000, SpacingHz: 6.25, SymbolPeriod: 160 * time.Millisecond,
		BT: 2, Amp: 0.5, Rate: rate}
	g, err := NewTones(cfg)
	if err != nil {
		t.Fatal(err)
	}
	x := drain(t, g.Fill, 1<<22)
	sps := 0.16 * rate
	if want := int(math.Round(sps * 5)); len(x) != want {
		t.Fatalf("%d samples, want %d", len(x), want)
	}
	// middle of the stream: constant envelope
	for i := int(sps); i < len(x)-int(sps); i += 53 {
		if m := cmplx.Abs(complex128(x[i])); math.Abs(m-0.5) > 1e-5 {
			t.Fatalf("envelope %v at %d", m, i)
		}
	}
	// at the centre of each symbol the frequency is that symbol's tone (the Gaussian settles near the middle)
	for k, s := range cfg.Symbols {
		i := int((float64(k) + 0.5) * sps)
		want := cfg.BaseHz + float64(s)*cfg.SpacingHz
		got := instFreq(x, i, rate)
		tol := 0.25 * cfg.SpacingHz * 7 // neighbouring symbols differ by up to 7 steps; BT=2 leaves a few percent
		if math.Abs(got-want) > tol*0.2 {
			t.Errorf("symbol %d: %.2f Hz, want %.2f", k, got, want)
		}
	}
	if m := cmplx.Abs(complex128(x[0])); m > 1e-3 {
		t.Errorf("the first sample is %v: no ramp", m)
	}
}

func TestTonesPlainCPFSKHitsTheExactTone(t *testing.T) {
	const rate = 12000
	g, err := NewTones(TonesConfig{Symbols: []int{2, 2, 2}, BaseHz: 500, SpacingHz: 20, SymbolPeriod: 100 * time.Millisecond, Amp: 1, Rate: rate})
	if err != nil {
		t.Fatal(err)
	}
	x := drain(t, g.Fill, 1<<20)
	if f := instFreq(x, 1800, rate); math.Abs(f-540) > 0.01 {
		t.Errorf("%v Hz", f)
	}
}

func TestTonesValidation(t *testing.T) {
	bad := []TonesConfig{
		{Rate: 0, SymbolPeriod: time.Second, Symbols: []int{0}},
		{Rate: 8000, SymbolPeriod: 0, Symbols: []int{0}},
		{Rate: 8000, SymbolPeriod: time.Second},
		{Rate: 8000, SymbolPeriod: time.Second, Symbols: []int{-1}},
		{Rate: 8000, SymbolPeriod: 200 * time.Microsecond, Symbols: []int{0}},
	}
	for i, c := range bad {
		if _, err := NewTones(c); err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
}

func TestNextSlot(t *testing.T) {
	base := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)
	cases := []struct {
		now, want time.Duration
		period    time.Duration
	}{
		{0, 500 * time.Millisecond, 15 * time.Second},
		{500 * time.Millisecond, 500 * time.Millisecond, 15 * time.Second},
		{501 * time.Millisecond, 15*time.Second + 500*time.Millisecond, 15 * time.Second},
		{14 * time.Second, 15*time.Second + 500*time.Millisecond, 15 * time.Second},
		{8 * time.Second, 8 * time.Second, 7500 * time.Millisecond}, // 7.5 s slots start at 0.5, 8.0, 15.5 s
		{8001 * time.Millisecond, 15500 * time.Millisecond, 7500 * time.Millisecond},
	}
	for _, c := range cases {
		got := NextSlot(base.Add(c.now), c.period, 500*time.Millisecond)
		if want := base.Add(c.want); !got.Equal(want) {
			t.Errorf("now +%v period %v: got +%v, want +%v", c.now, c.period, got.Sub(base), want.Sub(base))
		}
	}
	if s := NextSlot(time.Now(), 15*time.Second, 500*time.Millisecond); s.Before(time.Now()) {
		t.Error("a slot in the past")
	}
}

// The pulse is a step of one symbol through a Gaussian filter: the convolution of the two, done here by summing.
func TestGaussianPulse(t *testing.T) {
	for _, bt := range []float64{0.3, 0.5, 1, 2} {
		sigma := math.Sqrt(math.Ln2) / (twoPi * bt)
		for _, at := range []float64{0, 0.2, 0.5, -0.5, 0.8, 1.4} {
			const steps = 20000
			want := 0.0
			for i := range steps {
				d := at - 0.5 + (float64(i)+0.5)/steps
				want += math.Exp(-d*d/(2*sigma*sigma)) / (sigma * math.Sqrt(twoPi)) / steps
			}
			if got := GaussianPulse(at, bt); math.Abs(got-want) > 1e-6 {
				t.Errorf("BT %v at %v: %v, want %v", bt, at, got, want)
			}
		}
		sum := 0.0
		for k := -6; k <= 6; k++ {
			sum += GaussianPulse(0.3+float64(k), bt)
		}
		if math.Abs(sum-1) > 1e-9 {
			t.Errorf("BT %v: the pulses add up to %v", bt, sum)
		}
	}
}

func TestGaussianStepsReachEveryTone(t *testing.T) {
	sps := 100.5 // not a whole number of samples
	symbols := []int{3, 3, 3, 0, 0, 0}
	f := gaussianSteps(symbols, int(sps*6), sps, 1)
	if math.Abs(f[0]-3) > 1e-9 || math.Abs(f[len(f)-1]) > 1e-9 {
		t.Errorf("ends at %v and %v", f[0], f[len(f)-1])
	}
	if middle := f[int(3*sps)]; math.Abs(middle-1.5) > 0.05 {
		t.Errorf("half way at %v", middle)
	}
	for i := 1; i < len(f); i++ {
		if f[i] > f[i-1]+1e-12 {
			t.Fatalf("the frequency goes back up at %d", i)
		}
	}
}
