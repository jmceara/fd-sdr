// Overlap-save structure ported from SatWebReceiver crates/swr-dsp/src/filter/fftfir.rs (relicensed under
// Apache-2.0 by its author); multiband extension after Borgerding, "Turning overlap-save into a
// multiband mixing, downsampling filter bank", IEEE Signal Processing Magazine, 2006.

package channelizer

import (
	"errors"
	"math"
	"math/bits"

	"git.jonis.com.br/jmaurin/fd-sdr/dsp"
	"git.jonis.com.br/jmaurin/fd-sdr/dsp/fft"
)

// Errors returned by the constructors.
var (
	// ErrConfig is returned for an invalid bank configuration.
	ErrConfig = errors.New("channelizer: invalid configuration")
	// ErrChannel is returned for a channel that does not fit the bank (offset
	// outside the band, invalid filter specification).
	ErrChannel = errors.New("channelizer: invalid channel")
	// ErrFilterTooLong is returned when the channel filter needs more taps than
	// the overlap allows (Overlap + 1): widen the transition or raise Overlap.
	ErrFilterTooLong = errors.New("channelizer: channel filter longer than the overlap allows")
)

// Defaults of a ChannelSpec field left at zero.
const (
	// DefaultPassbandHz keeps AM voice (≤ 3 kHz) plus 1 kHz of carrier offset.
	DefaultPassbandHz = 4000
	// DefaultAttenuationDB is the stopband attenuation of the channel filter.
	DefaultAttenuationDB = 70
	// defaultChannelSize is M of DefaultConfig: 128 bins → 125 Hz bins at a
	// 16 kHz channel rate.
	defaultChannelSize = 128
	// minChannelRate is the lowest channel rate DefaultConfig picks.
	minChannelRate = 12000
	// widestPassband is the passband, as a share of the channel rate, that
	// DefaultConfig's overlap holds (5 kHz at 16 kHz: the 10 kHz voice filter
	// of a 25 kHz channel).
	widestPassband = 5.0 / 16
)

// Config is the shape of a bank. The channel rate is ChannelSize·SampleRate/
// FFTSize; one FFT of FFTSize runs every Hop() = FFTSize − Overlap input
// samples and each channel gets Hop()/Decimation() samples per hop.
type Config struct {
	SampleRate  float64 // input rate, samples/s
	FFTSize     int     // N: power of two, ≥ 2·ChannelSize
	ChannelSize int     // M: power of two ≥ 2 (bins per channel, size of the inverse FFT)
	// Overlap is the number of samples shared by consecutive FFT blocks; the
	// channel filter has at most Overlap + 1 taps. A multiple of FFTSize/
	// ChannelSize in (0, FFTSize); 0 selects FFTSize/4.
	Overlap int
}

// DefaultConfig returns M = 128, the largest power-of-two decimation D whose
// channel rate fs/D is ≥ 12 kHz, N = M·D and the overlap of the widest channel
// filter it expects (passband 5/16 of the channel rate, stopband at half of
// it, default attenuation), rounded up to a multiple of D. At 2.048 MS/s that
// is N = 16384, Overlap 3072 (16 kHz channels, 125 Hz bins, 5 kHz passband);
// at 1.024 MS/s N = 8192, Overlap 1536. A wider channel gets
// ErrFilterTooLong. The overlap used to be N/4: one FFT every 12288 samples
// instead of 13312 at 2.048 MS/s, 8 % more FFTs for nothing.
func DefaultConfig(sampleRate float64) Config {
	d := 1
	for sampleRate/float64(2*d) >= minChannelRate && d < 1<<20 {
		d *= 2
	}
	c := Config{SampleRate: sampleRate, FFTSize: defaultChannelSize * d, ChannelSize: defaultChannelSize}
	rate := c.ChannelRate()
	taps := dsp.KaiserTaps(DefaultAttenuationDB+dsp.DesignMarginDB, (rate/2-rate*widestPassband)/sampleRate)
	if ov := (taps - 1 + d - 1) / d * d; ov > 0 && ov <= c.FFTSize/4 {
		c.Overlap = ov
	}
	return c
}

func isPow2(n int) bool { return n > 0 && bits.OnesCount(uint(n)) == 1 }

// normalized validates c and fills the default overlap.
func (c Config) normalized() (Config, error) {
	if !(c.SampleRate > 0) || math.IsInf(c.SampleRate, 0) ||
		!isPow2(c.FFTSize) || !isPow2(c.ChannelSize) || c.ChannelSize < 2 || c.FFTSize < 2*c.ChannelSize {
		return c, ErrConfig
	}
	if c.Overlap == 0 {
		c.Overlap = c.FFTSize / 4
	}
	d := c.Decimation()
	if c.Overlap < 0 || c.Overlap >= c.FFTSize || c.Overlap%d != 0 {
		return c, ErrConfig
	}
	return c, nil
}

// Decimation returns D = FFTSize/ChannelSize.
func (c Config) Decimation() int { return c.FFTSize / c.ChannelSize }

// ChannelRate returns the output rate of every channel, M·fs/N.
func (c Config) ChannelRate() float64 { return c.SampleRate / float64(c.Decimation()) }

// BinHz returns the FFT bin spacing fs/N.
func (c Config) BinHz() float64 { return c.SampleRate / float64(c.FFTSize) }

// Hop returns the number of new input samples per FFT (N − Overlap).
func (c Config) Hop() int { return c.FFTSize - c.Overlap }

// MaxTaps returns the longest channel filter the overlap allows.
func (c Config) MaxTaps() int { return min(c.Overlap+1, dsp.MaxTaps) }

// ChannelSpec is one channel of a bank.
type ChannelSpec struct {
	// OffsetHz is the channel centre minus the tuner centre.
	OffsetHz float64
	// PassbandHz is the one-sided flat band; 0 selects DefaultPassbandHz.
	PassbandHz float64
	// StopbandHz is where the attenuation is reached; 0 selects ChannelRate/2,
	// which is also the maximum (bins beyond it are not kept).
	StopbandHz float64
	// AttenuationDB is the stopband attenuation (21..150); 0 selects
	// DefaultAttenuationDB.
	AttenuationDB float64
}

// normalized fills the defaults and validates s against the bank config.
func (s ChannelSpec) normalized(c Config) (ChannelSpec, error) {
	half := c.ChannelRate() / 2
	if s.PassbandHz == 0 {
		s.PassbandHz = DefaultPassbandHz
	}
	if s.StopbandHz == 0 {
		s.StopbandHz = half
	}
	if s.AttenuationDB == 0 {
		s.AttenuationDB = DefaultAttenuationDB
	}
	ok := !math.IsNaN(s.OffsetHz) && math.Abs(s.OffsetHz)+half <= c.SampleRate/2 &&
		s.PassbandHz > 0 && s.StopbandHz > s.PassbandHz && s.StopbandHz <= half &&
		s.AttenuationDB >= 21 && s.AttenuationDB <= 150
	if !ok {
		return s, ErrChannel
	}
	return s, nil
}

// filterKey identifies a designed response; channels with the same filter
// share it.
type filterKey struct {
	pass, stop, att float64
}

// response is a channel filter: the taps and the M bins of its N-point
// frequency response in inverse-FFT order (index i < M/2 is bin i, index
// i ≥ M/2 is bin i − M), scaled by 1/N so the M-point inverse FFT returns
// unit-gain samples. Immutable once built.
type response struct {
	taps []float32
	bins []complex64
}

// designTaps returns the Kaiser low-pass of spec at the input rate.
func designTaps(c Config, s ChannelSpec) ([]float32, error) {
	taps, err := dsp.Lowpass(dsp.LowpassSpec{
		SampleRate:    c.SampleRate,
		PassbandHz:    s.PassbandHz,
		TransitionHz:  s.StopbandHz - s.PassbandHz,
		AttenuationDB: s.AttenuationDB,
	})
	if err != nil {
		if n := dsp.KaiserTaps(s.AttenuationDB+dsp.DesignMarginDB, (s.StopbandHz-s.PassbandHz)/c.SampleRate); n > c.MaxTaps() {
			return nil, ErrFilterTooLong
		}
		return nil, ErrChannel
	}
	if len(taps) > c.MaxTaps() {
		return nil, ErrFilterTooLong
	}
	return taps, nil
}

// newResponse designs the filter of s and its M kept bins. It allocates (it
// runs when a channel is added, never per hop).
func newResponse(c Config, s ChannelSpec) (*response, error) {
	taps, err := designTaps(c, s)
	if err != nil {
		return nil, err
	}
	n, m := c.FFTSize, c.ChannelSize
	plan, err := fft.NewPlan(n)
	if err != nil {
		return nil, ErrConfig
	}
	full := make([]complex64, n)
	scale := float32(1 / float64(n))
	for i, h := range taps {
		full[i] = complex(h*scale, 0)
	}
	plan.Forward(full, full)
	bins := make([]complex64, m)
	copy(bins[:m/2], full[:m/2])
	copy(bins[m/2:], full[n-m/2:])
	return &response{taps: taps, bins: bins}, nil
}
