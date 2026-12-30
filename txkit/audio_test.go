package txkit

import (
	"errors"
	"fmt"
	"io"
	"math"
	"math/cmplx"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/dsp"
	"github.com/jmceara/fd-sdr/dsp/fft"
)

const audioTestRate = 200_000

// reading gives audio to a transmission.
func reading(audio []float32) func([]float32) {
	return func(dst []float32) { audio = audio[copy(dst, audio):] }
}

func tones(n, rate int, level float64, hz ...float64) []float32 {
	out := make([]float32, n)
	for i := range out {
		for _, f := range hz {
			out[i] += float32(level * math.Sin(twoPi*f*float64(i)/float64(rate)))
		}
	}
	return out
}

func modulated(t testing.TB, audio []float32, c AudioConfig) []complex64 {
	t.Helper()
	c.Read, c.Samples = reading(audio), len(audio)
	if c.AudioRate == 0 {
		c.AudioRate = 8000
	}
	if c.Rate == 0 {
		c.Rate = audioTestRate
	}
	c.Amp, c.Depth = 0.5, 0.9
	a, err := NewAudio(c)
	if err != nil {
		t.Fatal(err)
	}
	var x []complex64
	for buf := make([]complex64, 1777); ; { // Not a multiple of anything inside.
		n, err := a.Fill(buf)
		x = append(x, buf[:n]...)
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil || n != len(buf) {
			t.Fatalf("%d samples, %v", n, err)
		}
	}
	if len(x) != a.Len() {
		t.Fatalf("%d samples instead of %d", len(x), a.Len())
	}
	for i, v := range x {
		if m := cmplx.Abs(complex128(v)); !(m <= c.Amp*(1+1e-6)) {
			t.Fatalf("a level of %v at %d", m, i)
		}
	}
	return x
}

// powerIn is the power from one frequency to another, of 1 in all.
func powerIn(x []complex64, rate int, low, high float64) float64 {
	const size = 1 << 15
	plan, _ := fft.NewPlan(size)
	window, frame := dsp.WindowBlackmanHarris.Coefficients(size), make([]complex64, size)
	in, all := 0.0, 0.0
	for at := 0; at+size <= len(x); at += size / 2 {
		for i, w := range window {
			frame[i] = x[at+i] * complex(w, 0)
		}
		plan.Forward(frame, frame)
		for k, v := range frame {
			f := float64(k) * float64(rate) / size
			if k >= size/2 {
				f -= float64(rate)
			}
			p := float64(real(v))*float64(real(v)) + float64(imag(v))*float64(imag(v))
			if all += p; f >= low && f <= high {
				in += p
			}
		}
	}
	return in / all
}

func toDB(power float64) float64 { return 10 * math.Log10(max(power, 1e-20)) }

func TestSidebandHasItsLevelAndPlace(t *testing.T) {
	for _, rate := range []int{8000, 12000, 48000} {
		x := modulated(t, tones(rate, rate, 1, 1000), AudioConfig{Modulation: USB, AudioRate: rate})
		y := modulated(t, tones(rate, rate, 1, 1000), AudioConfig{Modulation: LSB, AudioRate: rate})
		for i := len(x) / 4; i < len(x)*3/4; i++ {
			// The sine of the audio is the real part, at its time.
			want := 0.5 * cmplx.Rect(1, twoPi*1000*float64(i)/audioTestRate-math.Pi/2)
			got := complex128(x[i])
			// At rates that are not multiples it may be half a sample away.
			if math.Abs(cmplx.Abs(got)-0.5) > 0.002 || cmplx.Abs(got-want) > 0.5*twoPi*1000*0.5/audioTestRate+0.002 || y[i] != complex(real(x[i]), -imag(x[i])) {
				t.Fatalf("%d Hz: %v and %v at %d, want %v", rate, x[i], y[i], i, want)
			}
		}
		if other := toDB(powerIn(x[len(x)/4:len(x)*3/4], audioTestRate, -100_000, 0)); other > -60 {
			t.Errorf("%d Hz: %.1f dB in the other sideband", rate, other)
		}
	}
}

func TestAMFollowsTheAudio(t *testing.T) {
	x := modulated(t, tones(8000, 8000, 1, 1000), AudioConfig{Modulation: AM})
	for i := len(x) / 4; i < len(x)*3/4; i++ {
		want := 0.5 * (1 + 0.9*math.Sin(twoPi*1000*float64(i)/audioTestRate)) / 1.9
		if math.Abs(float64(real(x[i]))-want) > 0.002 || imag(x[i]) != 0 {
			t.Fatalf("%v at %d, want %.3f", x[i], i, want)
		}
	}
}

// Without emphasis the deviation is that of the audio at every tone; with it, 6 dB per octave.
func TestDeviationOfFM(t *testing.T) {
	deviation := func(hz, level float64, emphasis bool) float64 {
		x := modulated(t, tones(8000, 8000, level, hz), AudioConfig{Modulation: FM, DeviationHz: 5000, Emphasis: emphasis})
		most := 0.0
		for i := len(x) / 4; i < len(x)*3/4; i++ {
			most = max(most, math.Abs(instFreq(x, i, audioTestRate)))
		}
		return most
	}
	for _, hz := range []float64{200, 300, 1000, 2000, 2800} {
		if got := deviation(hz, 1, false); math.Abs(got-5000) > 25 {
			t.Errorf("%.0f Hz: a deviation of %.0f Hz", hz, got)
		}
		away := 20 * math.Log10(deviation(hz, 0.2, true)/1000/(hz/1000))
		if hz >= 300 && (away > 1 || away < -3) {
			t.Errorf("%.0f Hz: %.1f dB from the slope", hz, away)
		}
		if got := deviation(hz, 1, true); got > 5001 {
			t.Errorf("%.0f Hz with emphasis: a deviation of %.0f Hz", hz, got)
		}
	}
}

// Audio much louder than full scale is as wide as any other.
func TestLoudAudioStaysInItsPlace(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	audio := make([]float32, 5*8000)
	for i := range audio {
		audio[i] = float32(3 * random.NormFloat64())
	}
	audio[9000] = float32(math.NaN())
	for name, c := range map[string]AudioConfig{
		"USB": {Modulation: USB}, "LSB": {Modulation: LSB}, "AM": {Modulation: AM},
		"FM": {Modulation: FM, DeviationHz: 5000, Emphasis: true}, "narrow FM": {Modulation: FM, DeviationHz: 2500},
	} {
		x := modulated(t, audio, c)
		low, high := -c.Reach(), c.Reach()
		switch c.Modulation {
		case USB:
			low = 0
		case LSB:
			high = 0
		}
		out := 1 - powerIn(x, audioTestRate, low, high)
		far := toDB(1 - powerIn(x, audioTestRate, 2*low-1000, 2*high+1000))
		t.Logf("%s: %.3f%% outside, %.1f dB far away", name, 100*out, far)
		if out > 0.01 || far > -50 {
			t.Errorf("%s: %.2f%% outside, %.1f dB far away", name, 100*out, far)
		}
	}
}

func TestEndsOfAudio(t *testing.T) {
	c := AudioConfig{Modulation: FM, DeviationHz: 2500, LeadIn: 100 * time.Millisecond, LeadOut: 50 * time.Millisecond}
	x := modulated(t, tones(800, 8000, 1, 1000), c)
	if len(x) != audioTestRate/4 {
		t.Errorf("%d samples", len(x))
	}
	if first, last := cmplx.Abs(complex128(x[0])), cmplx.Abs(complex128(x[len(x)-1])); first > 1e-3 || last > 1e-3 {
		t.Errorf("it begins at %v and ends at %v", first, last)
	}
	// The carrier alone before and after the audio, but for the 22 ms that the filter rings.
	for _, at := range []int{5000, 15_000, 45_000, 48_000} {
		if f := instFreq(x, at, audioTestRate); math.Abs(f) > 5 {
			t.Errorf("%.0f Hz at %d", f, at)
		}
	}
	if f := instFreq(x, audioTestRate/10+50, audioTestRate); f < 2000 { // A quarter of the first cycle.
		t.Errorf("the audio did not begin: %.0f Hz", f)
	}
	if y := modulated(t, tones(800, 8000, 1, 1000), AudioConfig{Modulation: USB, LeadIn: c.LeadIn}); cmplx.Abs(complex128(y[10_000])) > 1e-4 {
		t.Errorf("a sideband is not silent before its audio: %v", y[10_000])
	}
}

func TestRefusedAudio(t *testing.T) {
	good := AudioConfig{Read: func([]float32) {}, Samples: 1, AudioRate: 8000, Rate: 50_000, Modulation: FM, DeviationHz: 5000, Amp: 0.5}
	if _, err := NewAudio(good); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*AudioConfig){
		"no audio": func(c *AudioConfig) { c.Read = nil }, "empty": func(c *AudioConfig) { c.Samples = 0 },
		"slow audio": func(c *AudioConfig) { c.AudioRate = 4000 }, "slow": func(c *AudioConfig) { c.Rate = 8000 },
		"no deviation": func(c *AudioConfig) { c.DeviationHz = 0 }, "too wide": func(c *AudioConfig) { c.DeviationHz = 25_000 },
		"no depth": func(c *AudioConfig) { c.Modulation = AM }, "unknown": func(c *AudioConfig) { c.Modulation = 9 },
		"too loud": func(c *AudioConfig) { c.Amp = 1.1 }, "not a number": func(c *AudioConfig) { c.Amp = math.NaN() },
		"negative": func(c *AudioConfig) { c.LeadIn = -1 },
	} {
		c := good
		change(&c)
		if _, err := NewAudio(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func BenchmarkAudio(b *testing.B) {
	for _, m := range []Modulation{USB, AM, FM} {
		b.Run(fmt.Sprint(m), func(b *testing.B) {
			audio := tones(8000, 8000, 0.9, 1000)
			a, err := NewAudio(AudioConfig{Read: func(dst []float32) { copy(dst, audio) }, Samples: math.MaxInt32, AudioRate: 8000,
				Rate: audioTestRate, Modulation: m, Depth: 0.9, DeviationHz: 5000, Emphasis: true, Amp: 0.5})
			if err != nil {
				b.Fatal(err)
			}
			buf := make([]complex64, audioTestRate/100)
			b.ReportAllocs()
			for b.Loop() { // 10 ms of signal
				if _, err := a.Fill(buf); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
