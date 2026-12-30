package txkit

import (
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/jmceara/fd-sdr/dsp"
)

// Modulation is how audio is put on a carrier.
type Modulation int

const (
	// USB and LSB are one sideband without carrier: the audio is above or below the centre.
	USB Modulation = iota
	LSB
	// AM is a carrier at the centre with both sidebands.
	AM
	// FM is a carrier at the centre whose frequency follows the audio.
	FM
)

const (
	// The audio that is sent. What is outside AudioLowHz and AudioHighHz begins to fall there, and is gone
	// audioSlopeHz further, so that a sideband never crosses the carrier nor goes beyond 3 kHz.
	AudioLowHz, AudioHighHz = 100, 2900
	audioSlopeHz            = 100
	audioCentreHz           = (AudioLowHz + AudioHighHz) / 2

	audioRejectDB = 70 // of the filter of the audio, and of the images of its rate

	// Pre-emphasis of voice FM: 6 dB per octave from 300 to 3000 Hz, within the +1 and -3 dB that TIA-603 gives
	// a transmitter. It changes nothing at 1 kHz.
	emphasisCornerHz, emphasisUnityHz = 150, 1000

	// limiterTime is each of the two means that smooth the gain of the limiter.
	limiterTime = 2500 * time.Microsecond

	audioPiece = 256 // samples of audio modulated at a time
)

// AudioConfig describes audio to transmit.
type AudioConfig struct {
	// Read fills dst with the next samples, from -1 to 1. Exactly Samples of them are asked for, in order, while the
	// transmission runs, so it must not wait.
	Read    func(dst []float32)
	Samples int
	// AudioRate is that of Read, from 8000 to 48000.
	AudioRate int
	// Rate is that of the samples made, at least AudioRate and twice what Reach gives.
	Rate int

	Modulation Modulation
	// Depth of AM for audio at full scale, above 0 and up to 1.
	Depth float64
	// DeviationHz is the peak deviation of FM, for audio at full scale. It is never exceeded.
	DeviationHz float64
	// Emphasis sends the highs of FM stronger, as voice radios expect. Data and pictures go flat, without it.
	Emphasis bool

	// Amp is the largest magnitude: that of a full scale tone in a sideband, of the peaks in AM, and of the
	// carrier in FM.
	Amp float64
	// Ramp is how long the level takes to rise at the start and to fall at the end (default 5 ms).
	Ramp time.Duration
	// LeadIn and LeadOut go around the audio: the carrier alone in AM and FM, silence in a sideband.
	LeadIn, LeadOut time.Duration
}

// Reach is how far from the centre the signal goes, in Hz: all of it in a sideband and in AM, and by the rule of
// Carson in FM.
func (c AudioConfig) Reach() float64 {
	const top = AudioHighHz + audioSlopeHz
	if c.Modulation == FM {
		return c.DeviationHz + top
	}
	return top
}

func (c AudioConfig) validate() error {
	switch {
	case c.Read == nil || c.Samples <= 0:
		return errors.New("txkit: there is no audio")
	case c.AudioRate < 8000 || c.AudioRate > 48000:
		return fmt.Errorf("txkit: audio at %d samples per second; from 8000 to 48000", c.AudioRate)
	case c.Modulation < USB || c.Modulation > FM:
		return fmt.Errorf("txkit: unknown modulation %d", c.Modulation)
	case c.Modulation == AM && !(c.Depth > 0 && c.Depth <= 1):
		return fmt.Errorf("txkit: AM with a depth of %v", c.Depth)
	case c.Modulation == FM && !(c.DeviationHz > 0 && c.DeviationHz <= 100_000):
		return fmt.Errorf("txkit: FM with a deviation of %v Hz", c.DeviationHz)
	case c.Rate < c.AudioRate || float64(c.Rate) < 2*c.Reach():
		return fmt.Errorf("txkit: the signal does not fit in %d samples per second", c.Rate)
	case !(c.Amp > 0 && c.Amp <= 1):
		return fmt.Errorf("txkit: a level of %v", c.Amp)
	case c.Ramp < 0 || c.LeadIn < 0 || c.LeadOut < 0:
		return errors.New("txkit: a negative time")
	}
	return nil
}

// Audio modulates audio while it is sent: it keeps a few milliseconds of it, whatever its length. What is louder
// than full scale is turned down smoothly, not cut, so it does not disturb the neighbouring frequencies.
type Audio struct {
	c        AudioConfig
	lead     int // samples of audio before the first one that is read
	read     int // samples of audio taken, with those of silence
	down, up *dsp.NCO
	filter   *dsp.FIR
	turn     complex64 // corrects the phase for the delay of the filter
	rise     *dsp.Rational
	limit    *limiter

	unity, keep, last float64 // of the pre-emphasis
	step, phase       float64 // of FM, in radians

	raw       [audioPiece]float32
	x, y      [audioPiece]complex64
	made      []complex64
	next, end int // in made
	skip      int // the delay of the chain, which is not sent
	at, size  int // samples given, and in all
	ramp      int
}

// NewAudio prepares a transmission of audio.
func NewAudio(c AudioConfig) (*Audio, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	if c.Ramp == 0 {
		c.Ramp = 5 * time.Millisecond
	}
	audioRate, rate := float64(c.AudioRate), float64(c.Rate)
	// The third method of D. K. Weaver, "A third method of generation and detection of single-sideband signals",
	// Proc. IRE 44(12), 1956: the audio goes to zero, through a low-pass filter, and back to its place. Only its
	// positive frequencies are left, and the real part of that is the filtered audio.
	taps, err := dsp.Lowpass(dsp.LowpassSpec{SampleRate: audioRate, PassbandHz: (AudioHighHz - AudioLowHz) / 2,
		TransitionHz: audioSlopeHz, AttenuationDB: audioRejectDB})
	if err != nil {
		return nil, err
	}
	a := &Audio{c: c, lead: int(math.Round(c.LeadIn.Seconds() * audioRate))}
	if a.filter, err = dsp.NewFIR(taps); err != nil {
		return nil, err
	}
	if a.down, err = dsp.NewNCO(audioRate, -audioCentreHz); err != nil {
		return nil, err
	}
	if a.up, err = dsp.NewNCO(audioRate, audioCentreHz); err != nil {
		return nil, err
	}
	late := float64(len(taps)-1) / 2
	sin, cos := math.Sincos(-twoPi * math.Mod(audioCentreHz*late/audioRate, 1))
	a.turn = complex(float32(cos), float32(sin))
	if a.rise, err = dsp.NewRational(c.Rate, c.AudioRate, dsp.ResamplerSpec{AttenuationDB: audioRejectDB,
		PassbandFraction: (AudioHighHz + audioSlopeHz) / (audioRate / 2)}); err != nil {
		return nil, fmt.Errorf("txkit: from %d to %d samples per second: %w", c.AudioRate, c.Rate, err)
	}
	a.made = make([]complex64, a.rise.OutputsFor(audioPiece)+1)
	a.limit = newLimiter(max(int(limiterTime.Seconds()*rate), 2))
	a.skip = int(math.Round((late+a.rise.Delay())*rate/audioRate)) + a.limit.delayed()

	a.keep = math.Exp(-twoPi * emphasisCornerHz / rate)
	a.unity = 1 / math.Sqrt(1-2*a.keep*math.Cos(twoPi*emphasisUnityHz/rate)+a.keep*a.keep)
	a.step = twoPi * c.DeviationHz / rate

	all := int64(a.lead) + int64(c.Samples) + int64(math.Round(c.LeadOut.Seconds()*audioRate))
	a.size = int(all * int64(c.Rate) / int64(c.AudioRate))
	a.ramp = min(int(c.Ramp.Seconds()*rate), a.size/2)
	return a, nil
}

// Len is the number of samples the transmission has.
func (a *Audio) Len() int { return a.size }

// Fill implements driver.TxSource.
func (a *Audio) Fill(dst []complex64) (int, error) {
	n := 0
	for n < len(dst) && a.at < a.size {
		if a.next == a.end {
			a.more()
			continue
		}
		k := min(len(dst)-n, a.end-a.next, a.size-a.at)
		a.modulate(dst[n:n+k], a.made[a.next:a.next+k])
		n, a.next = n+k, a.next+k
	}
	if a.at >= a.size {
		return n, io.EOF
	}
	return n, nil
}

// more takes a piece of audio, and leaves it filtered, limited and at the rate of the samples in made. After the end
// of the audio there is silence, for as long as it is asked for.
func (a *Audio) more() {
	before := min(max(a.lead-a.read, 0), audioPiece)
	from := a.read + before - a.lead
	k := min(max(a.c.Samples-from, 0), audioPiece-before)
	clear(a.raw[:])
	if k > 0 {
		a.c.Read(a.raw[before : before+k])
	}
	a.read += audioPiece
	for i, v := range a.raw {
		if !(v >= -1000 && v <= 1000) { // One value that is not a number would stay in the chain.
			v = 0
		}
		a.x[i] = complex(2*v, 0) // Half of it is in the frequencies that go.
	}
	a.down.Process(a.x[:], a.x[:])
	a.filter.Process(a.y[:], a.x[:])
	a.up.Process(a.y[:], a.y[:])
	for i, v := range a.y {
		a.y[i] = v * a.turn
	}
	made, _ := a.rise.Process(a.made, a.y[:])
	whole := a.c.Modulation == USB || a.c.Modulation == LSB
	for i, v := range a.made[:made] {
		if !whole {
			v = complex(real(v), 0)
		}
		if a.c.Modulation == FM && a.c.Emphasis {
			now := float64(real(v))
			v = complex(float32((now-a.keep*a.last)*a.unity), 0)
			a.last = now
		}
		a.made[i] = a.limit.pass(v)
	}
	a.next = min(a.skip, made)
	a.skip -= a.next
	a.end = made
}

func (a *Audio) modulate(dst, src []complex64) {
	amp := float32(a.c.Amp)
	for i, v := range src {
		switch a.c.Modulation {
		case LSB:
			v = complex(real(v)*amp, -imag(v)*amp)
		case AM:
			depth := float32(a.c.Depth)
			v = complex(amp*(1+depth*real(v))/(1+depth), 0)
		case FM:
			if a.phase += a.step * float64(real(v)); math.Abs(a.phase) > math.Pi {
				a.phase -= math.Copysign(twoPi, a.phase)
			}
			sin, cos := math.Sincos(a.phase)
			v = complex(amp*float32(cos), amp*float32(sin))
		default:
			v = complex(real(v)*amp, imag(v)*amp)
		}
		if near := min(a.at, a.size-1-a.at); near < a.ramp {
			level := float32(0.5 - 0.5*math.Cos(math.Pi*float64(near)/float64(a.ramp)))
			v = complex(real(v)*level, imag(v)*level)
		}
		dst[i] = v
		a.at++
	}
}

// limiter keeps the magnitude up to 1. It sees the peaks before they leave, and turns the level down and up again
// slowly around them: the least gain in a window, smoothed by two means that together are as long as the window, is
// never above what each sample needs.
type limiter struct {
	mean   int         // samples of each mean
	window int64       // samples in which the least gain counts
	ring   []complex64 // the samples that wait
	slot   int

	now   int64
	busy  int64 // samples until every gain is 1 again
	least []need
	head  int // of least, a ring
	held  int

	first, second       []int64 // the values in each mean
	place               int
	sumFirst, sumSecond int64
	scale               float64
}

// need is the gain for one sample, when it is below 1.
type need struct{ at, gain int64 }

// fullGain is 1 in whole numbers: with them the sums stay exact however long the transmission is.
const fullGain = 1 << 30

func newLimiter(mean int) *limiter {
	l := &limiter{mean: mean, window: int64(2*mean - 1), ring: make([]complex64, 2*mean-2), least: make([]need, 2*mean-1),
		first: make([]int64, mean), second: make([]int64, mean), scale: 1 / (float64(mean) * float64(mean) * fullGain)}
	l.sumFirst = int64(mean) * fullGain
	l.sumSecond = int64(mean) * l.sumFirst
	for i := range mean {
		l.first[i], l.second[i] = fullGain, l.sumFirst
	}
	return l
}

// delayed is how many samples come out after they went in.
func (l *limiter) delayed() int { return len(l.ring) }

func (l *limiter) pass(x complex64) complex64 {
	gain := int64(fullGain)
	if power := float64(real(x))*float64(real(x)) + float64(imag(x))*float64(imag(x)); power > 1 {
		gain = int64(fullGain / math.Sqrt(power))
		l.busy = l.window + int64(2*l.mean)
	}
	out := l.ring[l.slot]
	l.ring[l.slot] = x
	if l.slot++; l.slot == len(l.ring) {
		l.slot = 0
	}
	l.now++
	if l.busy == 0 {
		return out
	}
	l.busy--
	size := len(l.least)
	if l.held > 0 && l.least[l.head].at <= l.now-l.window {
		l.head, l.held = (l.head+1)%size, l.held-1
	}
	if gain < fullGain {
		for l.held > 0 && l.least[(l.head+l.held-1)%size].gain >= gain {
			l.held--
		}
		l.least[(l.head+l.held)%size] = need{l.now, gain}
		l.held++
	}
	least := int64(fullGain)
	if l.held > 0 {
		least = l.least[l.head].gain
	}
	l.sumFirst += least - l.first[l.place]
	l.first[l.place] = least
	l.sumSecond += l.sumFirst - l.second[l.place]
	l.second[l.place] = l.sumFirst
	if l.place++; l.place == l.mean {
		l.place = 0
	}
	level := float32(float64(l.sumSecond) * l.scale)
	return complex(real(out)*level, imag(out)*level)
}
