package driver

import (
	"context"
	"time"
)

// Sink receives sample blocks from a running device. Push must never block:
// a slow consumer is the consumer's problem, the driver then drops the block
// (Pool.Drop) and the gap shows in Block.Seq. The sink owns the block and must
// Release it.
type Sink interface {
	Push(b *Block)
}

// GainMode selects how GainSpec is interpreted.
type GainMode uint8

const (
	// GainAuto lets the tuner/driver AGC decide.
	GainAuto GainMode = iota
	// GainDB sets one overall gain in dB (snapped to the nearest supported step).
	GainDB
	// GainStages sets each named gain element (for example "LNA", "MIX", "VGA").
	GainStages
	// GainIndex selects a vendor preset (Airspy linearity/sensitivity 0..21).
	GainIndex
)

// GainSpec describes the requested gain.
type GainSpec struct {
	Mode   GainMode
	DB     float64            // GainDB
	Stages map[string]float64 // GainStages, dB per element
	Index  int                // GainIndex
}

// GainStage describes one adjustable gain element.
type GainStage struct {
	Name   string
	MinDB  float64
	MaxDB  float64
	StepDB float64 // 0 = continuous
}

// Info identifies a device.
type Info struct {
	Driver string // "rtlsdr", "airspy", "airspyhf", "soapy", "rtltcp", "spyserver", "sdrpp", "kiwisdr", "iqfile", "fake"
	ID     string // stable id to keep in a configuration, for example "rtl-00000001"
	Serial string
	Name   string
	Tuner  string // tuner/chip description when known
}

// Capabilities lists what a device can do.
type Capabilities struct {
	SampleRates []int       // supported rates in samples/s; empty with RateMin/RateMax set means a range
	RateMin     int         // range limits when SampleRates is empty
	RateMax     int         //
	FreqMinHz   int64       // tunable range
	FreqMaxHz   int64       //
	Formats     []Format    // native output formats, preferred first
	GainsDB     []float64   // discrete overall gains, when the device has them
	GainStages  []GainStage // per-stage elements, when exposed
	AutoGain    bool
	// BiasTee: the antenna feed (bias-tee / rf bias) can be switched by
	// SetBiasTee. A UI shows the switch only when true.
	BiasTee bool
	// BiasTeeLocked: the feed is on and cannot be switched off (RTL-SDR Blog
	// unit whose EEPROM forces it); a UI shows the switch on and disabled.
	BiasTeeLocked bool
	PPM           bool
	PPMLimit      int // SetPPM takes -PPMLimit to PPMLimit; 0 = the device states no limit
	DirectSample  bool
	// MaxSpanHz is the usable bandwidth for remote receivers (0 = the sample rate).
	MaxSpanHz int
}

// Device is one receiver, local or remote. Methods are safe to call before
// Start; after Start, SetCenter, SetGain and SetPPM retune the live stream (the
// first block after SetCenter has Retuned set). Implementations return
// ErrBusy, ErrLost, ErrNotFound or an ErrUnavailable-matching error, never
// panic. Native drivers also offer Err() error and Done() <-chan struct{} to
// report a stream that ended on its own (ErrLost).
type Device interface {
	Info() Info
	Capabilities() Capabilities
	SetCenter(hz int64) error
	SetSampleRate(rate int) error
	SetGain(g GainSpec) error
	SetPPM(ppm int) error
	SetBiasTee(on bool) error
	// Start begins streaming into sink and returns at once; the stream ends when
	// ctx is cancelled or Close is called.
	Start(ctx context.Context, sink Sink) error
	// Close stops the stream, waits for the producer goroutine and frees the device.
	Close() error
}

// BlockSizer is implemented by devices whose block length can be chosen
// before Start. Longer blocks cost less per second (fewer callbacks and
// hand-offs); shorter ones lose less after a retune (the block that spans it
// is discarded) and add less latency. A running stream keeps its blocks.
type BlockSizer interface {
	SetBlockDuration(d time.Duration)
}

// Inputs of SetDirectSampling.
const (
	DirectOff = 0 // through the tuner
	DirectI   = 1 // the ADC's I input
	DirectQ   = 2 // the ADC's Q input (RTL-SDR Blog V3: the antenna port, for HF)
)

// DirectSamplingBelowHz: under it an R820T has no tuning range, so only the ADC input receives.
const DirectSamplingBelowHz = 24_000_000

// DirectSampler is implemented by receivers whose ADC can be fed without the tuner (Capabilities.DirectSample).
// There is no tuner gain on those inputs. An ADC that samples at 28.8 MHz overlaps two images above 14.4 MHz.
type DirectSampler interface {
	// SetDirectSampling selects DirectOff, DirectI or DirectQ; call it before SetGain and SetCenter.
	SetDirectSampling(mode int) error
	// DirectSamplingFor is the input to use automatically at a centre frequency: DirectQ below the tuner's range
	// on a unit with no converter in front (an R820T), DirectOff otherwise. A unit with a built-in converter
	// (RTL-SDR Blog V4) receives HF through its tuner and is never switched.
	DirectSamplingFor(centerHz int64) int
}

// BiasTeeReader is implemented by devices that can read the antenna feed
// state back from the hardware (Airspy GPIO, SoapySDR readSetting). RTL-SDR
// libraries cannot: their SetBiasTee only reports the write's return code.
type BiasTeeReader interface {
	BiasTee() (bool, error)
}
