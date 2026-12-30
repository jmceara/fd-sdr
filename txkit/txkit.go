// Package txkit builds the baseband samples a transmitter sends: a carrier, a tone, Morse code with a keyed
// envelope, and continuous-phase tone sequences (the FSK family used by FT8 and FT4), plus the helpers that
// start a transmission on a UTC slot. Every source implements driver.TxSource and produces complex samples of
// magnitude at most Amp; the frequency of a tone is an offset from the centre the radio is tuned to.
//
// The package encodes no messages: turning text into FT8/FT4 symbols (77 bits, CRC, LDPC, Gray mapping) is the job
// of the program that owns the protocol. It hands the symbol numbers to Tones.
package txkit

import (
	"errors"
	"io"
	"math"
	"strings"
	"time"
)

const twoPi = 2 * math.Pi

// phaseAcc is a phase accumulator kept in [0, 2π).
type phaseAcc struct{ ph float64 }

func (p *phaseAcc) step(inc float64) complex64 {
	p.ph += inc
	if p.ph >= twoPi {
		p.ph -= twoPi * math.Floor(p.ph/twoPi)
	} else if p.ph < 0 {
		p.ph += twoPi * math.Ceil(-p.ph/twoPi)
	}
	return complex(float32(math.Cos(p.ph)), float32(math.Sin(p.ph)))
}

// Carrier is an unmodulated carrier at the centre frequency (DC in baseband) for Duration; a zero Duration
// never ends. Use it to find the frequency of the radio, not to communicate.
type Carrier struct {
	Amp      float64
	Rate     int
	Duration time.Duration
	n        int64
}

// Fill implements driver.TxSource.
func (c *Carrier) Fill(dst []complex64) (int, error) {
	limit := int64(math.MaxInt64)
	if c.Duration > 0 {
		limit = int64(c.Duration.Seconds() * float64(c.Rate))
	}
	k := len(dst)
	if rest := limit - c.n; rest < int64(k) {
		k = int(rest)
	}
	for i := 0; i < k; i++ {
		dst[i] = complex(float32(c.Amp), 0)
	}
	c.n += int64(k)
	if c.n >= limit {
		return k, io.EOF
	}
	return k, nil
}

// Tone is a steady tone OffsetHz away from the centre, for Duration (zero: never ends).
type Tone struct {
	OffsetHz float64
	Amp      float64
	Rate     int
	Duration time.Duration
	acc      phaseAcc
	n        int64
}

// Fill implements driver.TxSource.
func (t *Tone) Fill(dst []complex64) (int, error) {
	limit := int64(math.MaxInt64)
	if t.Duration > 0 {
		limit = int64(t.Duration.Seconds() * float64(t.Rate))
	}
	k := len(dst)
	if rest := limit - t.n; rest < int64(k) {
		k = int(rest)
	}
	inc := twoPi * t.OffsetHz / float64(t.Rate)
	a := float32(t.Amp)
	for i := 0; i < k; i++ {
		dst[i] = t.acc.step(inc) * complex(a, 0)
	}
	t.n += int64(k)
	if t.n >= limit {
		return k, io.EOF
	}
	return k, nil
}

var morse = map[rune]string{
	'A': ".-", 'B': "-...", 'C': "-.-.", 'D': "-..", 'E': ".", 'F': "..-.", 'G': "--.", 'H': "....", 'I': "..",
	'J': ".---", 'K': "-.-", 'L': ".-..", 'M': "--", 'N': "-.", 'O': "---", 'P': ".--.", 'Q': "--.-", 'R': ".-.",
	'S': "...", 'T': "-", 'U': "..-", 'V': "...-", 'W': ".--", 'X': "-..-", 'Y': "-.--", 'Z': "--..",
	'0': "-----", '1': ".----", '2': "..---", '3': "...--", '4': "....-", '5': ".....", '6': "-....", '7': "--...",
	'8': "---..", '9': "----.", '.': ".-.-.-", ',': "--..--", '?': "..--..", '/': "-..-.", '=': "-...-",
	'+': ".-.-.", '-': "-....-", '@': ".--.-.", ':': "---...", '\'': ".----.", '(': "-.--.", ')': "-.--.-",
}

// Morse returns the dots and dashes of one character, or "" if it has none (space included).
func Morse(r rune) string { return morse[r] }

// ErrNoMorse is returned for a character that has no Morse code.
var ErrNoMorse = errors.New("txkit: character without Morse code")

// CWConfig describes a Morse transmission. Timing follows the PARIS standard: one dot lasts 1.2/WPM seconds.
type CWConfig struct {
	Text     string
	WPM      float64
	OffsetHz float64 // the tone, relative to the centre (a CW signal is a keyed carrier at this offset)
	Amp      float64
	Rate     int
	// RiseTime is the time the envelope takes to go from 0 to full and back, which keeps the keying clicks narrow
	// (default 5 ms; at least 1 ms).
	RiseTime time.Duration
	// LeadIn and LeadOut are silence before the first and after the last element (default 0).
	LeadIn, LeadOut time.Duration
}

// CW is a Morse source. It ends with io.EOF after the text.
type CW struct {
	env []float32 // the whole envelope, one value per sample, 0..1
	pos int
	acc phaseAcc
	inc float64
	amp float32
}

// NewCW keys the text. Words are separated by spaces; text is upper-cased. A character with no Morse code is
// refused with ErrNoMorse (nothing is silently dropped).
func NewCW(c CWConfig) (*CW, error) {
	if c.WPM <= 0 || c.Rate <= 0 {
		return nil, errors.New("txkit: WPM and Rate must be positive")
	}
	rise := c.RiseTime
	if rise == 0 {
		rise = 5 * time.Millisecond
	}
	if rise < time.Millisecond {
		rise = time.Millisecond
	}
	dot := int(math.Round(1.2 / c.WPM * float64(c.Rate)))
	rn := int(rise.Seconds() * float64(c.Rate))
	if rn < 2 || 2*rn > dot {
		return nil, errors.New("txkit: the rise time does not fit in one dot at this speed")
	}
	var env []float32
	silence := func(n int) { env = append(env, make([]float32, n)...) }
	mark := func(n int) {
		for i := 0; i < n; i++ {
			v := 1.0
			switch {
			case i < rn:
				v = 0.5 - 0.5*math.Cos(math.Pi*float64(i)/float64(rn))
			case i >= n-rn:
				v = 0.5 - 0.5*math.Cos(math.Pi*float64(n-1-i)/float64(rn))
			}
			env = append(env, float32(v))
		}
	}
	silence(int(c.LeadIn.Seconds() * float64(c.Rate)))
	words := strings.Fields(strings.ToUpper(c.Text))
	for wi, w := range words {
		if wi > 0 {
			silence(7 * dot) // word gap
		}
		for ci, r := range w {
			code, ok := morse[r]
			if !ok {
				return nil, ErrNoMorse
			}
			if ci > 0 {
				silence(3 * dot) // letter gap
			}
			for ei, e := range code {
				if ei > 0 {
					silence(dot)
				}
				if e == '.' {
					mark(dot)
				} else {
					mark(3 * dot)
				}
			}
		}
	}
	silence(int(c.LeadOut.Seconds() * float64(c.Rate)))
	return &CW{env: env, inc: twoPi * c.OffsetHz / float64(c.Rate), amp: float32(c.Amp)}, nil
}

// Len is the number of samples the transmission has.
func (c *CW) Len() int { return len(c.env) }

// Fill implements driver.TxSource.
func (c *CW) Fill(dst []complex64) (int, error) {
	n := 0
	for n < len(dst) && c.pos < len(c.env) {
		dst[n] = c.acc.step(c.inc) * complex(c.amp*c.env[c.pos], 0)
		n++
		c.pos++
	}
	if c.pos >= len(c.env) {
		return n, io.EOF
	}
	return n, nil
}

// TonesConfig describes a continuous-phase multiple frequency-shift keyed transmission.
type TonesConfig struct {
	// Symbols are the tone numbers, each in 0..M-1.
	Symbols []int
	// BaseHz is the offset of tone 0 from the centre; tone k sits at BaseHz + k*SpacingHz.
	BaseHz, SpacingHz float64
	// SymbolPeriod is how long one symbol lasts.
	SymbolPeriod time.Duration
	// BT is the Gaussian filter bandwidth-time product applied to the frequency steps; 0 means no filter (plain
	// CPFSK). FT8 uses 2.0 and FT4 uses 1.0 in their public descriptions.
	BT float64
	// RampSymbols is the length, in fractions of one symbol, of the raised-cosine rise at the start and the fall at
	// the end of the amplitude (default 0.1; FT8 and FT4 describe a short ramp).
	Ramp float64
	Amp  float64
	Rate int
	// LeadIn and LeadOut are silence before and after.
	LeadIn, LeadOut time.Duration
}

// Tones is a continuous-phase tone-sequence source.
type Tones struct {
	buf []complex64
	pos int
}

// NewTones renders the whole transmission (a few hundred thousand samples for one FT8 slot) so Fill never computes
// in the real-time path.
func NewTones(c TonesConfig) (*Tones, error) {
	if c.Rate <= 0 || c.SymbolPeriod <= 0 || len(c.Symbols) == 0 {
		return nil, errors.New("txkit: Rate, SymbolPeriod and Symbols are required")
	}
	sps := c.SymbolPeriod.Seconds() * float64(c.Rate)
	if sps < 4 {
		return nil, errors.New("txkit: fewer than 4 samples per symbol")
	}
	for _, s := range c.Symbols {
		if s < 0 {
			return nil, errors.New("txkit: negative symbol")
		}
	}
	ramp := c.Ramp
	if ramp == 0 {
		ramp = 0.1
	}
	nsym := len(c.Symbols)
	total := int(math.Round(sps * float64(nsym)))
	// Frequency per sample: the step sequence, optionally smoothed with the Gaussian filter.
	var freq []float64
	if c.BT > 0 {
		freq = gaussianSteps(c.Symbols, total, sps, c.BT)
	} else {
		freq = make([]float64, total)
		for i := range freq {
			freq[i] = float64(c.Symbols[min(int(float64(i)/sps), nsym-1)])
		}
	}
	for i, tone := range freq {
		freq[i] = c.BaseHz + tone*c.SpacingHz
	}
	lead := int(c.LeadIn.Seconds() * float64(c.Rate))
	tail := int(c.LeadOut.Seconds() * float64(c.Rate))
	out := make([]complex64, lead+total+tail)
	rn := int(ramp * sps)
	var acc phaseAcc
	a := c.Amp
	for i := 0; i < total; i++ {
		g := 1.0
		switch {
		case rn > 0 && i < rn:
			g = 0.5 - 0.5*math.Cos(math.Pi*float64(i)/float64(rn))
		case rn > 0 && i >= total-rn:
			g = 0.5 - 0.5*math.Cos(math.Pi*float64(total-1-i)/float64(rn))
		}
		out[lead+i] = acc.step(twoPi*freq[i]/float64(c.Rate)) * complex(float32(a*g), 0)
	}
	return &Tones{buf: out}, nil
}

// GaussianPulse is the shape of one frequency step after a Gaussian filter of bandwidth-time product bt: the part of the
// step present t symbols away from the middle of its symbol. The pulses of a run of equal symbols add up to 1.
// S. Franke, B. Somerville, J. Taylor, "The FT4 and FT8 Communication Protocols", QEX July/August 2020, equation 3.
func GaussianPulse(t, bt float64) float64 {
	k := math.Pi * math.Sqrt(2/math.Ln2) * bt
	return (math.Erf(k*(t+0.5)) - math.Erf(k*(t-0.5))) / 2
}

// gaussianSteps is the frequency of each of total samples, in tones above tone 0, with sps samples in a symbol. The first
// and the last symbol go on beyond the ends, so that no step is seen there.
func gaussianSteps(symbols []int, total int, sps, bt float64) []float64 {
	// Symbols on each side whose pulse still reaches the middle one: half a symbol of its own and three deviations of the
	// filter, sqrt(ln2)/(2π·BT) of a symbol each.
	reach := int(math.Ceil(0.5 + 3*math.Sqrt(math.Ln2)/(twoPi*bt)))
	out := make([]float64, total)
	for i := range out {
		at := (float64(i) + 0.5) / sps
		middle := int(at)
		var sum, whole float64
		for k := middle - reach; k <= middle+reach; k++ {
			p := GaussianPulse(at-float64(k)-0.5, bt)
			sum += p * float64(symbols[min(max(k, 0), len(symbols)-1)])
			whole += p
		}
		out[i] = sum / whole
	}
	return out
}

// Len is the number of samples.
func (t *Tones) Len() int { return len(t.buf) }

// Fill implements driver.TxSource.
func (t *Tones) Fill(dst []complex64) (int, error) {
	n := copy(dst, t.buf[t.pos:])
	t.pos += n
	if t.pos >= len(t.buf) {
		return n, io.EOF
	}
	return n, nil
}

// NextSlot returns the start of the next slot of a repeating schedule that begins at the Unix epoch: slots of the
// given period (15 s for FT8, 7.5 s for FT4, 60 s for an RTTY-style minute...), plus a fixed delay into the slot
// where the signal must start (0.5 s for FT8 and FT4). If now is exactly at a start, that start is returned.
func NextSlot(now time.Time, period, delay time.Duration) time.Time {
	p := period.Nanoseconds()
	n := now.UnixNano() - delay.Nanoseconds()
	k := n / p
	if n%p > 0 {
		k++ // round up; for a negative n, Go's division already rounds toward zero (up)
	}
	return time.Unix(0, k*p+delay.Nanoseconds()).UTC()
}
