// Package calib measures a receiver's frequency error and follows its slow
// drift.
//
// A cheap dongle's reference crystal is off by some parts per million (ppm):
// every signal appears shifted by the same fraction of its frequency. Measuring
// one carrier whose frequency is known gives the error
//
//	error_ppm = (f_measured − f_nominal) / f_nominal × 1e6
//
// and the frequency correction a driver applies (librtlsdr's "ppm") moves the
// other way: a reference that runs fast by x ppm tunes x ppm high, so every
// signal shows x ppm low. Correction returns the new setting.
//
// Capture mixes the band around the clicked carrier to baseband and decimates
// it; FindCarrier locates the strongest line in it with a long FFT (about 1 Hz
// per bin) refined by interpolation, far finer than the 0.2 ppm (24 Hz at
// 120 MHz) the receiver needs.
package calib

import (
	"errors"
	"math"
	"sort"

	"github.com/jmceara/fd-sdr/dsp"
	"github.com/jmceara/fd-sdr/dsp/fft"
)

// Capture defaults.
const (
	// CaptureRate is the decimated rate a capture aims for (the result is
	// sampleRate/⌊sampleRate/CaptureRate⌋).
	CaptureRate = 64_000
	// CaptureLen is the number of decimated samples: about one second, so the
	// FFT bin is about 1 Hz.
	CaptureLen = 1 << 16
	// MaxSpanHz is the widest search around the clicked frequency: ±50 ppm at
	// 136 MHz is ±6.8 kHz, an uncalibrated dongle without a TCXO can be further.
	MaxSpanHz = 20_000
	// DefaultSpanHz is the search when the caller does not say.
	DefaultSpanHz = 10_000
	// MinSNRDB is the weakest carrier FindCarrier accepts: the highest of some
	// 20 000 noise bins is about 12 dB over their median.
	MinSNRDB = 16
)

// Errors.
var (
	ErrParam     = errors.New("calib: invalid parameter")
	ErrNoCarrier = errors.New("calib: no carrier stands out of the noise there")
)

// ErrorPPM is the frequency error of a carrier measured at measuredHz whose
// true frequency is nominalHz.
func ErrorPPM(measuredHz, nominalHz float64) float64 {
	if nominalHz == 0 {
		return 0
	}
	return (measuredHz - nominalHz) / nominalHz * 1e6
}

// Correction is the frequency correction to set after measuring errPPM while
// currentPPM was applied.
func Correction(currentPPM, errPPM float64) float64 { return currentPPM - errPPM }

// Capture brings the band around one frequency of an IQ stream to baseband,
// low-passes and decimates it, and keeps a fixed number of samples. It is fed
// by the receiver's processing goroutine and handed over when full.
type Capture struct {
	nco  *dsp.NCO
	dec  *dsp.FIRDecimator
	rate float64
	out  []complex64
	n    int
	tmp  []complex64
}

// NewCapture prepares a capture of the band around offsetHz (relative to the
// stream's centre) of a stream at sampleRate. The low-pass keeps ±MaxSpanHz.
func NewCapture(sampleRate, offsetHz float64) (*Capture, error) {
	d := int(sampleRate / CaptureRate)
	if d < 1 || math.Abs(offsetHz) > sampleRate/2 {
		return nil, ErrParam
	}
	outRate := sampleRate / float64(d)
	pass := min(MaxSpanHz, 0.4*outRate)
	var taps []float32
	if d > 1 {
		// what lands within ±pass after decimation comes from outRate−pass and up: the stopband starts there
		tr := min(outRate-2*pass, sampleRate/2-pass)
		var err error
		if taps, err = dsp.Lowpass(dsp.LowpassSpec{SampleRate: sampleRate, PassbandHz: pass, TransitionHz: tr, AttenuationDB: 60}); err != nil {
			return nil, err
		}
	} else {
		taps = []float32{1}
	}
	nco, err := dsp.NewNCO(sampleRate, -offsetHz)
	if err != nil {
		return nil, err
	}
	dec, err := dsp.NewFIRDecimator(taps, d)
	if err != nil {
		return nil, err
	}
	return &Capture{nco: nco, dec: dec, rate: outRate, out: make([]complex64, CaptureLen), tmp: make([]complex64, 0, 2048)}, nil
}

// Push feeds samples; it reports true once the capture is full (later samples
// are ignored).
func (c *Capture) Push(x []complex64) bool {
	for len(x) > 0 && c.n < len(c.out) {
		k := min(len(x), 2048)
		if cap(c.tmp) < k {
			c.tmp = make([]complex64, k)
		}
		t := c.tmp[:k]
		c.nco.Process(t, x[:k])
		nOut, nIn := c.dec.Process(c.out[c.n:], t)
		c.n += nOut
		if nIn < k { // the capture filled up inside this piece
			break
		}
		x = x[k:]
	}
	return c.n >= len(c.out)
}

// Full reports whether the capture holds CaptureLen samples.
func (c *Capture) Full() bool { return c.n >= len(c.out) }

// Samples returns the decimated samples captured so far.
func (c *Capture) Samples() []complex64 { return c.out[:c.n] }

// Rate is the decimated sample rate.
func (c *Capture) Rate() float64 { return c.rate }

// Carrier is a measured spectral line.
type Carrier struct {
	OffsetHz float64 // relative to the capture's centre
	SNRDB    float64 // line power over the median power of the searched band
}

// FindCarrier returns the strongest line within ±spanHz of the centre of x
// (sampled at rate). Its frequency is refined by a parabola through the
// logarithm of the three bins around the peak (Hann window: the error is a
// small fraction of a bin). ErrNoCarrier when the peak is less than MinSNRDB
// above the median.
func FindCarrier(x []complex64, rate, spanHz float64) (Carrier, error) {
	n := 1
	for n*2 <= len(x) {
		n *= 2
	}
	if n < 1024 || !(rate > 0) || !(spanHz > 0) {
		return Carrier{}, ErrParam
	}
	x = x[len(x)-n:]
	plan, err := fft.NewPlan(n)
	if err != nil {
		return Carrier{}, err
	}
	in := make([]complex64, n)
	for i, v := range x {
		w := float32(0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n)))
		in[i] = v * complex(w, 0)
	}
	out := make([]complex64, n)
	plan.Forward(out, in)
	binHz := rate / float64(n)
	k := min(int(spanHz/binHz), n/2-2)
	pow := make([]float64, 2*k+1) // bins −k..k
	for i := -k; i <= k; i++ {
		v := out[(i+n)%n]
		pow[i+k] = float64(real(v))*float64(real(v)) + float64(imag(v))*float64(imag(v)) + 1e-30
	}
	best := 1
	for i := 1; i < len(pow)-1; i++ {
		if pow[i] > pow[best] {
			best = i
		}
	}
	sorted := append([]float64(nil), pow...)
	sort.Float64s(sorted)
	med := sorted[len(sorted)/2]
	snr := 10 * math.Log10(pow[best]/med)
	if snr < MinSNRDB {
		return Carrier{SNRDB: snr}, ErrNoCarrier
	}
	a, b, c := math.Log(pow[best-1]), math.Log(pow[best]), math.Log(pow[best+1])
	delta := 0.0
	if den := a - 2*b + c; den < 0 {
		delta = 0.5 * (a - c) / den
	}
	return Carrier{OffsetHz: (float64(best-k) + delta) * binHz, SNRDB: snr}, nil
}
