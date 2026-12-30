package voice

import (
	"math"
	"math/cmplx"
	"math/rand/v2"
	"testing"
)

// The references are sums of tones, computed here in double precision without the code under test.

type tone struct{ frequency, amplitude, phase float64 }

// at is the value of the tone at a time in samples.
func (t tone) at(sample float64, rate int) complex128 {
	return cmplx.Rect(t.amplitude, 2*math.Pi*t.frequency*sample/float64(rate)+t.phase)
}

func sum(tones []tone, sample float64, rate int) (total complex128) {
	for _, t := range tones {
		total += t.at(sample, rate)
	}
	return total
}

func randomTones(random *rand.Rand, count int, low, high, amplitude float64) []tone {
	tones := make([]tone, count)
	for i := range tones {
		tones[i] = tone{low + (high-low)*random.Float64(), amplitude, 2 * math.Pi * random.Float64()}
	}
	return tones
}

func audioOf(tones []tone, n, rate int) []float32 {
	x := make([]float32, n)
	for i := range x {
		x[i] = float32(real(sum(tones, float64(i), rate)))
	}
	return x
}

func realNoise(random *rand.Rand, n int, rms float64) []float32 {
	x := make([]float32, n)
	for i := range x {
		x[i] = float32(random.NormFloat64() * rms)
	}
	return x
}

func db(ratio float64) float64 { return 20 * math.Log10(ratio) }

func rms(x []float32) float64 {
	total := 0.0
	for _, v := range x {
		total += float64(v) * float64(v)
	}
	return math.Sqrt(total / float64(len(x)))
}

// amplitude measures one frequency of real audio, with a window against leakage.
func amplitude(x []float32, frequency float64, rate int) float64 {
	var total complex128
	weights := 0.0
	for i, v := range x {
		w := 1 - math.Cos(2*math.Pi*float64(i)/float64(len(x)))
		weights += w
		total += complex(w*float64(v), 0) * cmplx.Rect(1, -2*math.Pi*frequency*float64(i)/float64(rate))
	}
	return 2 * cmplx.Abs(total) / weights
}

// errorDB compares output with a reference, relative to the reference, after skipping the start.
func errorDB(got []float32, skip int, want func(i int) float64) float64 {
	wrong, right := 0.0, 0.0
	for i := skip; i < len(got); i++ {
		w := want(i)
		wrong += (float64(got[i]) - w) * (float64(got[i]) - w)
		right += w * w
	}
	return 10 * math.Log10(wrong/right)
}

func must[T any](t testing.TB) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}
