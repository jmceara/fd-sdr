// Package adsbtest makes 1090 MHz test signals: Mode S and Mode A/C replies
// with known content, modulated as ICAO Annex 10 Vol. IV §3.1.1 and §3.1.2.2 describe,
// filtered like a receiver does, with noise, as 8-bit IQ. It has no use
// outside tests and benches.
package adsbtest

import (
	"math"
	"math/cmplx"
	"math/rand/v2"
)

// Reply is one transmission.
type Reply struct {
	At     float64 // s, first edge of the preamble (or of F1)
	Data   []byte  // 7 or 14 bytes (Mode S), 2 bytes (Mode A/C)
	Amp    float64 // pulse amplitude, 1 = full scale
	Offset float64 // Hz from the centre; a transponder may be 1 MHz off
	Phase  float64 // rad
}

// Signal is a stretch of the band.
type Signal struct {
	Rate    int     // samples/s
	Seconds float64 //
	Noise   float64 // RMS of the complex noise, 1 = full scale
	DC      complex128
	Seed    uint64
	Replies []Reply
}

// AmpFor is the pulse amplitude that stands snrDB above noise of the given RMS
// (peak pulse power over noise power in the sampled bandwidth).
func AmpFor(noise, snrDB float64) float64 { return noise * math.Pow(10, snrDB/20) }

// Edge times of a transponder pulse (§3.1.1.7.1 and §3.1.2.2.4: rise 0.05 to
// 0.1 µs, decay 0.05 to 0.2 µs).
const (
	rise  = 0.075e-6
	decay = 0.1e-6
)

// pulses lists the starts and lengths (s) of the pulses of a reply.
func pulses(data []byte) (at []float64, width float64) {
	const us = 1e-6
	if len(data) == 2 {
		// Mode A/C (§3.1.1.6): F1, C1 A1 C2 A2 C4 A4 X B1 D1 B2 D2 B4 D4, F2
		// every 1.45 µs, then SPI 4.35 µs after F2. The word is 0 A4 A2 A1 0 B4
		// B2 B1 SPI C4 C2 C1 0 D4 D2 D1.
		v := uint(data[0])<<8 | uint(data[1])
		at = append(at, 0)
		for i, bit := range []uint{4, 12, 5, 13, 6, 14, 16, 8, 0, 9, 1, 10, 2} {
			if bit < 16 && v>>bit&1 != 0 {
				at = append(at, float64(i+1)*1.45*us)
			}
		}
		at = append(at, 20.3*us)
		if v>>7&1 != 0 {
			at = append(at, 24.65*us)
		}
		return at, 0.45 * us
	}
	at = append(at, 0, 1*us, 3.5*us, 4.5*us)
	for i := range 8 * len(data) {
		t := 8*us + float64(i)*us
		if data[i/8]>>(7-i%8)&1 == 0 {
			t += 0.5 * us
		}
		at = append(at, t)
	}
	return at, 0.5 * us
}

// over is how much finer than the output the transmitted signal is computed.
const over = 10

// Render returns the samples, interleaved offset-binary 8-bit I,Q.
func (s Signal) Render() []byte {
	rng := rand.New(rand.NewPCG(s.Seed, 0x1090))
	n := int(math.Round(s.Seconds * float64(s.Rate)))
	x := make([]complex128, n)
	taps := lowpass(over*8+1, 0.46/over)
	for _, r := range s.Replies {
		s.add(x, taps, r)
	}
	out := make([]byte, 2*n)
	q := func(v float64) byte {
		return byte(math.Max(0, math.Min(255, math.Round(127.5+127.5*v))))
	}
	sd := s.Noise / math.Sqrt2
	for i, v := range x {
		v += s.DC + complex(sd*rng.NormFloat64(), sd*rng.NormFloat64())
		out[2*i], out[2*i+1] = q(real(v)), q(imag(v))
	}
	return out
}

func (s Signal) add(x []complex128, taps []float64, r Reply) {
	at, width := pulses(r.Data)
	fs := float64(s.Rate) * over
	first := int(math.Floor(r.At*float64(s.Rate))) - len(taps)/over
	last := at[len(at)-1] + 1e-6
	count := int(last*float64(s.Rate)) + 2*len(taps)/over + 2
	// The envelope on the fine grid that starts at output sample first.
	env := make([]complex128, count*over+len(taps))
	t0 := float64(first)/float64(s.Rate) - r.At
	for _, p := range at {
		from := int(math.Floor((p - rise - t0) * fs))
		to := int(math.Ceil((p + width + decay - t0) * fs))
		for i := max(from, 0); i <= to && i < len(env); i++ {
			t := t0 + float64(i)/fs - p
			// Edges centred on the nominal pulse.
			v := math.Min((t+rise/2)/rise, (width+decay/2-t)/decay)
			v = math.Max(0, math.Min(1, v))
			env[i] += complex(v, 0)
		}
	}
	for i := range env {
		if env[i] != 0 {
			env[i] *= complex(r.Amp, 0) * cmplx.Rect(1, r.Phase+2*math.Pi*r.Offset*float64(i)/fs)
		}
	}
	half := len(taps) / 2
	for k := range count {
		i := first + k
		if i < 0 || i >= len(x) {
			continue
		}
		var v complex128
		for t, h := range taps {
			j := k*over + t - half
			if j >= 0 && j < len(env) {
				v += complex(h, 0) * env[j]
			}
		}
		x[i] += v
	}
}

// lowpass is a Hann-windowed sinc with unit gain; cut in cycles per sample.
func lowpass(n int, cut float64) []float64 {
	h := make([]float64, n)
	var sum float64
	for i := range h {
		t := float64(i - n/2)
		v := 2 * cut
		if t != 0 {
			v = math.Sin(2*math.Pi*cut*t) / (math.Pi * t)
		}
		h[i] = v * (0.5 + 0.5*math.Cos(2*math.Pi*t/float64(n+1)))
		sum += h[i]
	}
	for i := range h {
		h[i] /= sum
	}
	return h
}
