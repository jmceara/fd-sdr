package voice

import (
	"errors"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/jmceara/fd-sdr/dsp"
)

func TestNotchRemovesOnlyItsFrequency(t *testing.T) {
	const rate = 48000
	for f, limit := range map[float64][2]float64{ // dB, at least and at most
		1000: {-400, -60}, 950: {-3.2, -2.8}, 1051: {-3.2, -2.8}, 500: {-0.2, 0.01}, 2000: {-0.2, 0.01},
	} {
		n := must[*Notch](t)(NewNotch(rate, 1000, 101))
		x := audioOf([]tone{{f, 0.5, 0}}, 2*rate, rate)
		n.Process(x)
		if got := db(amplitude(x[rate:], f, rate) / 0.5); got < limit[0] || got > limit[1] {
			t.Errorf("%v Hz: %.2f dB", f, got)
		}
	}
}

func TestAutoNotchFindsTones(t *testing.T) {
	const rate = 48000
	random := rand.New(rand.NewPCG(15, 16))
	a := must[*AutoNotch](t)(NewAutoNotch(rate))
	// Three carriers 20 dB above noise of the width of a voice; then other three.
	for _, carriers := range [][]float64{{620, 1410, 2300}, {480, 1000, 1900}} {
		voice := randomTones(random, 200, 300, 2700, 0.002)
		x := audioOf(voice, 3*rate, rate)
		before := rms(x)
		for _, f := range carriers {
			for i, v := range audioOf([]tone{{f, 0.2, 1}}, len(x), rate) {
				x[i] += v
			}
		}
		a.Process(x)
		for _, f := range carriers {
			got := db(amplitude(x[2*rate:], f, rate) / 0.2)
			t.Logf("%4.0f Hz: %.1f dB", f, got)
			if got > -35 {
				t.Errorf("%.0f Hz: only %.1f dB", f, got)
			}
		}
		if got := db(rms(x[2*rate:]) / before); math.Abs(got) > 3 {
			t.Errorf("the rest changed by %.1f dB", got)
		}
	}
}

// voiceLike is a buzz with the harmonics, the syllables and the pauses of speech.
func voiceLike(n, rate int) []float32 {
	x := make([]float32, n)
	for i := range x {
		t := float64(i) / float64(rate)
		syllable := max(math.Sin(2*math.Pi*3*t), 0) * max(0, math.Copysign(1, math.Sin(2*math.Pi*0.4*t)))
		pitch := 2 * math.Pi * (120*t + 2*math.Sin(2*math.Pi*2*t))
		for h := 3.0; h <= 20; h++ {
			x[i] += float32(0.05 * syllable * math.Sin(h*pitch+h*h))
		}
	}
	return x
}

func TestNoiseReductionImprovesTheVoice(t *testing.T) {
	random := rand.New(rand.NewPCG(17, 18))
	for _, rate := range []int{8000, 48000} {
		n := must[*NoiseReducer](t)(NewNoiseReducer(rate, 12))
		voice := voiceLike(10*rate, rate)
		x := make([]float32, len(voice))
		// White noise with the same power in the band of the voice at any rate.
		for i, v := range realNoise(random, len(x), rms(voice)*math.Sqrt(float64(rate)/8000)*0.7) {
			x[i] = voice[i] + v
		}
		start := 2 * rate
		before := errorDB(x, start, func(i int) float64 { return float64(voice[i]) })
		n.Process(x)
		after := errorDB(x, start, func(i int) float64 { return float64(voice[i-n.Delay()]) })
		t.Logf("%d Hz: error of %.1f dB became %.1f dB", rate, before, after)
		if before-after < 4 {
			t.Errorf("%d Hz: error of %.1f dB became %.1f dB", rate, before, after)
		}
	}
}

func TestNoiseReductionLowersNoiseByTheDepth(t *testing.T) {
	const rate = 48000
	random := rand.New(rand.NewPCG(19, 20))
	n := must[*NoiseReducer](t)(NewNoiseReducer(rate, 15))
	for _, level := range []float64{0.001, 0.1, 0.01} { // follows the noise up and down
		x := realNoise(random, 6*rate, level)
		n.Process(x)
		got := db(rms(x[5*rate:]) / level)
		t.Logf("noise at %v: %.1f dB", level, got)
		if got > -12 || got < -15.5 {
			t.Errorf("noise at %v lowered by %.1f dB", level, got)
		}
	}
	// A clean signal goes through whole.
	n.Reset()
	voice := voiceLike(5*rate, rate)
	x := append([]float32(nil), voice...)
	n.Process(x)
	if got := errorDB(x, rate, func(i int) float64 { return float64(voice[i-n.Delay()]) }); got > -20 {
		t.Errorf("clean voice changed by %.1f dB", got)
	}
}

// Values of E1 from Abramowitz and Stegun, tables 5.1 and 5.2.
func TestExponentialIntegral(t *testing.T) {
	for x, e1 := range map[float64]float64{0.1: 1.8229240, 0.5: 0.5597736, 1: 0.2193839, 2: 0.0489005, 10: 4.156969e-6} {
		if got := 2 * math.Log(halfExpE1(x)); math.Abs(got-e1) > 1e-6 {
			t.Errorf("E1(%v) = %v; want %v", x, got, e1)
		}
	}
}

func TestVoice_RefusesWhatItCannotDo(t *testing.T) {
	if _, err := NewNotch(8000, 4000, 100); !errors.Is(err, dsp.ErrInvalidParameter) {
		t.Errorf("a notch at half of the rate: %v", err)
	}
	if _, err := NewNotch(8000, math.NaN(), 100); !errors.Is(err, dsp.ErrInvalidParameter) {
		t.Errorf("a notch nowhere: %v", err)
	}
	if _, err := NewAutoNotch(4000); !errors.Is(err, dsp.ErrInvalidParameter) {
		t.Errorf("a slow automatic notch: %v", err)
	}
	if _, err := NewNoiseReducer(8000, 40); !errors.Is(err, dsp.ErrInvalidParameter) {
		t.Errorf("too much reduction: %v", err)
	}
}

func TestVoice_SurvivesBadSamplesAndAllocatesNothing(t *testing.T) {
	const rate = 8000
	notch := must[*Notch](t)(NewNotch(rate, 1000, 100))
	auto := must[*AutoNotch](t)(NewAutoNotch(rate))
	noise := must[*NoiseReducer](t)(NewNoiseReducer(rate, 12))
	x := make([]float32, 3000)
	for i, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 1e30} {
		x[100*i] = float32(bad)
	}
	run := func() {
		notch.Process(x)
		auto.Process(x)
		noise.Process(x)
	}
	if n := testing.AllocsPerRun(5, run); n != 0 {
		t.Errorf("%v allocations", n)
	}
	for i, v := range x {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			t.Fatalf("sample %d is %v", i, v)
		}
	}
}
