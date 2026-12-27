package cwrx

import (
	"io"
	"math/rand"
	"testing"
	"time"

	"github.com/jmceara/fd-sdr/txkit"
)

func render(t *testing.T, text string, wpm float64, rate int, offset float64) []complex64 {
	t.Helper()
	c, err := txkit.NewCW(txkit.CWConfig{Text: text, WPM: wpm, OffsetHz: offset, Amp: 0.5, Rate: rate, LeadIn: 200 * time.Millisecond, LeadOut: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	var all []complex64
	buf := make([]complex64, 4096)
	for {
		n, err := c.Fill(buf)
		all = append(all, buf[:n]...)
		if err == io.EOF {
			return all
		}
	}
}

func TestRoundTripAtSeveralSpeeds(t *testing.T) {
	const rate = 48000
	for _, wpm := range []float64{10, 18, 25, 35} {
		x := render(t, "CQ CQ DE PY2ABC 599 K", wpm, rate, 700)
		r := Decode(Envelope(x, rate, 700, 48), 48.0/rate)
		if r.Text != "CQ CQ DE PY2ABC 599 K" {
			t.Errorf("%v wpm: %q", wpm, r.Text)
		}
		if r.WPM < wpm*0.9 || r.WPM > wpm*1.1 {
			t.Errorf("%v wpm estimated as %.1f", wpm, r.WPM)
		}
	}
}

func TestWithNoiseAndATonedrift(t *testing.T) {
	const rate = 48000
	x := render(t, "TEST DE PU1XYZ", 20, rate, 705)
	rng := rand.New(rand.NewSource(1))
	for i := range x {
		x[i] += complex(float32(rng.NormFloat64()*0.15), float32(rng.NormFloat64()*0.15))
	}
	r := Decode(Envelope(x, rate, 700, 96), 96.0/rate) // 5 Hz off tune
	if r.Text != "TEST DE PU1XYZ" {
		t.Errorf("%q (%.1f wpm)", r.Text, r.WPM)
	}
}

func TestSilenceAndNoiseGiveNothing(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	x := make([]complex64, 48000)
	for i := range x {
		x[i] = complex(float32(rng.NormFloat64()*0.1), float32(rng.NormFloat64()*0.1))
	}
	if r := Decode(Envelope(x, 48000, 700, 96), 0.002); r.Text != "" {
		t.Errorf("decoded %q from noise", r.Text)
	}
	if r := Decode(nil, 0.001); r.Text != "" {
		t.Error("decoded from nothing")
	}
}
