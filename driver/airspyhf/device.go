package airspyhf

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/jmceara/fd-sdr/driver"
)

// Options configures Open.
type Options struct {
	LibPath string // libairspyhf override: file or directory
	Serial  string // 16 hex digits (empty = Index)
	Index   int    // position among the units listed when Serial is empty
	Rate    int    // one of the rates the unit lists (0 = the lowest listed)
	BiasTee bool   // antenna feed on at open (default off), on units and libraries that have it
	// AGCThresholdHigh raises the level at which the HF AGC starts to attenuate.
	AGCThresholdHigh bool
	// BlockBytes is the largest block (default 65536 = 8192 cf32 samples); longer transfers are split.
	BlockBytes int
}

const defaultBlockBytes = 65536

// Stage names of GainStages. ATT is an attenuation (0..48 dB in 6 dB steps, more is quieter) and switches the AGC off,
// unless StageAGC says otherwise; LNA is the preamplifier (0 or 6 dB) and leaves the AGC as it is. StageAGC (0 off,
// 1 on) and StageThreshold (0 low, 1 high) are switches, so that one GainSpec can say the whole front end.
const (
	StageATT       = "ATT"
	StageLNA       = "LNA"
	StageAGC       = "AGC"
	StageThreshold = "AGC_THRESHOLD"
)

const (
	attStepDB = 6
	attMaxDB  = 48
	lnaDB     = 6
)

// The two tuning ranges of the HF+ family; there is nothing between them.
const (
	hfMinHz  = 500
	hfMaxHz  = 31_000_000
	vhfMinHz = 60_000_000
	vhfMaxHz = 260_000_000
)

// Device is one open HF+. It implements driver.Device.
type Device struct {
	lib  lib
	h    handle
	opts Options
	info driver.Info
	pool *driver.Pool

	mu       sync.Mutex
	rates    []int
	rate     int
	firmware string
	basePPB  int32   // calibration stored in the unit; SetPPM adds to it, nothing is written to its flash
	agc, lna bool    // last commanded
	att      float64 // dB of attenuation last commanded
	biasTee  bool    // the unit and the library can switch the antenna feed
	started  bool
	closed   bool
	st       *stream

	center atomic.Int64
	gen    atomic.Uint64
}

var _ driver.Device = (*Device)(nil)

var errClosed = errors.New("airspyhf: device closed")

// Available reports whether libairspyhf loads with the default search (a failure is not cached, so installing the
// library makes it true without a restart).
func Available() bool {
	_, err := loadLib("")
	return err == nil
}

// List enumerates units by serial.
func List(libPath string) ([]driver.Info, error) {
	l, err := loadLib(libPath)
	if err != nil {
		return nil, err
	}
	return list(l)
}

func list(l lib) ([]driver.Info, error) {
	serials, code := l.listDevices()
	if code < 0 {
		return nil, codeErr("airspyhf_list_devices", code)
	}
	out := make([]driver.Info, 0, len(serials))
	for _, s := range serials {
		out = append(out, driver.Info{Driver: "airspyhf", ID: "airspyhf-" + serialHex(s), Serial: serialHex(s), Name: "Airspy HF+"})
	}
	return out, nil
}

func serialHex(s uint64) string { return fmt.Sprintf("%016X", s) }

// Open loads libairspyhf (if needed) and opens a unit.
func Open(o Options) (*Device, error) {
	l, err := loadLib(o.LibPath)
	if err != nil {
		return nil, err
	}
	return openWith(l, o)
}

func openWith(l lib, o Options) (*Device, error) {
	if o.BlockBytes == 0 {
		o.BlockBytes = defaultBlockBytes
	}
	if o.BlockBytes < 1024 || o.BlockBytes%driver.FormatCF32.BytesPerSample() != 0 {
		return nil, fmt.Errorf("airspyhf: block size %d", o.BlockBytes)
	}
	serials, code := l.listDevices()
	if code < 0 {
		return nil, codeErr("airspyhf_list_devices", code)
	}
	var serial uint64
	switch {
	case o.Serial != "":
		v, err := strconv.ParseUint(o.Serial, 16, 64)
		if err != nil {
			return nil, fmt.Errorf("airspyhf: serial %q is not hexadecimal", o.Serial)
		}
		serial = v
	case o.Index >= 0 && o.Index < len(serials):
		serial = serials[o.Index]
	default:
		return nil, fmt.Errorf("%w: no Airspy HF+ at index %d (%d listed)", driver.ErrNotFound, o.Index, len(serials))
	}

	h, code := l.openSN(serial)
	if code != rcSuccess || h == 0 {
		// the library answers the same code for "absent" and "claimed by another program"
		if slices.Contains(serials, serial) {
			return nil, fmt.Errorf("%w: Airspy HF+ %s is in use by another program", driver.ErrBusy, serialHex(serial))
		}
		return nil, fmt.Errorf("%w: no Airspy HF+ with serial %s (Windows also hides a unit another program holds)", driver.ErrNotFound, serialHex(serial))
	}
	d := &Device{lib: l, h: h, pool: driver.NewPool(o.BlockBytes)}
	fail := func(err error) (*Device, error) { l.close(h); return nil, err }

	// The antenna feed first, before any other setting.
	if n, code := l.biasTeeCount(h); code == rcSuccess && n > 0 {
		d.biasTee = true
		if code := l.setBiasTee(h, o.BiasTee); code != rcSuccess {
			return fail(codeErr("airspyhf_set_bias_tee", code))
		}
	} else if o.BiasTee {
		return fail(driver.Unavailable("airspyhf: this unit or this libairspyhf cannot power the antenna"))
	}
	if fw, code := l.version(h); code == rcSuccess {
		d.firmware = cleanText(fw)
	}
	d.info = driver.Info{Driver: "airspyhf", ID: "airspyhf-" + serialHex(serial), Serial: serialHex(serial), Name: "Airspy HF+"}

	rates, code := l.sampleRates(h)
	if code != rcSuccess || len(rates) == 0 {
		return fail(codeErr("airspyhf_get_samplerates", code))
	}
	for _, r := range rates {
		d.rates = append(d.rates, int(r))
	}
	slices.Sort(d.rates)
	if o.Rate == 0 {
		o.Rate = d.rates[0]
	}
	if !slices.Contains(d.rates, o.Rate) {
		return fail(fmt.Errorf("airspyhf: rate %d not listed by the unit %v", o.Rate, d.rates))
	}
	if code := l.setSampleRate(h, uint32(o.Rate)); code != rcSuccess {
		return fail(codeErr("airspyhf_set_samplerate", code))
	}
	d.rate = o.Rate
	if ppb, code := l.calibration(h); code == rcSuccess {
		d.basePPB = ppb
	}
	if code := l.setAGCThreshold(h, o.AGCThresholdHigh); code != rcSuccess {
		return fail(codeErr("airspyhf_set_hf_agc_threshold", code))
	}
	// The unit keeps the front end of whoever had it before, and cannot be asked how it is: it is set, so that
	// what the driver tells is true. AGC on, no attenuation and no preamplifier is how it powers up.
	for _, c := range []struct {
		call string
		code int32
	}{
		{"airspyhf_set_hf_att", l.setATT(h, 0)},
		{"airspyhf_set_hf_lna", l.setLNA(h, false)},
		{"airspyhf_set_hf_agc", l.setAGC(h, true)},
	} {
		if c.code != rcSuccess {
			return fail(codeErr(c.call, c.code))
		}
	}
	d.agc, d.opts = true, o
	return d, nil
}

// codeErr maps a libairspyhf return code to the driver's errors. The library has no finer codes, so a failed call
// on an open unit means the unit is gone.
func codeErr(call string, code int32) error {
	switch code {
	case rcError:
		return fmt.Errorf("%w: %s failed", driver.ErrLost, call)
	case rcUnsupported:
		return driver.Unavailable("airspyhf: " + call + " is not supported")
	}
	return fmt.Errorf("airspyhf: %s returned %d", call, code)
}

// Pool exposes the block pool.
func (d *Device) Pool() *driver.Pool { return d.pool }

// Info identifies the unit.
func (d *Device) Info() driver.Info { return d.info }

// Firmware returns the firmware version string.
func (d *Device) Firmware() string { return d.firmware }

// StoredPPB returns the frequency calibration stored in the unit, in parts per billion.
func (d *Device) StoredPPB() int { return int(d.basePPB) }

// Capabilities lists the unit's own rates, the outer limits of its two tuning ranges (SetCenter rejects the gap
// between 31 and 60 MHz), the attenuator and preamplifier stages and the AGC.
func (d *Device) Capabilities() driver.Capabilities {
	d.mu.Lock()
	defer d.mu.Unlock()
	return driver.Capabilities{
		SampleRates: append([]int(nil), d.rates...),
		FreqMinHz:   hfMinHz,
		FreqMaxHz:   vhfMaxHz,
		Formats:     []driver.Format{driver.FormatCF32},
		GainStages: []driver.GainStage{
			{Name: StageATT, MinDB: 0, MaxDB: attMaxDB, StepDB: attStepDB},
			{Name: StageLNA, MinDB: 0, MaxDB: lnaDB, StepDB: lnaDB},
			{Name: StageAGC, MinDB: 0, MaxDB: 1, StepDB: 1},
			{Name: StageThreshold, MinDB: 0, MaxDB: 1, StepDB: 1},
		},
		AutoGain: true,
		BiasTee:  d.biasTee,
		PPM:      true,
	}
}

func (d *Device) check() error {
	if d.closed {
		return errClosed
	}
	return nil
}

// SetCenter tunes the unit; the next block is marked Retuned.
func (d *Device) SetCenter(hz int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if !(hz >= hfMinHz && hz <= hfMaxHz) && !(hz >= vhfMinHz && hz <= vhfMaxHz) {
		return fmt.Errorf("airspyhf: %d Hz outside 0.5 kHz–31 MHz and 60–260 MHz", hz)
	}
	if code := d.lib.setFreq(d.h, uint32(hz)); code != rcSuccess {
		return codeErr("airspyhf_set_freq", code)
	}
	d.center.Store(hz)
	d.gen.Add(1)
	return nil
}

// SetSampleRate selects one of the listed rates; only while not streaming.
func (d *Device) SetSampleRate(rate int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if d.started {
		return fmt.Errorf("%w: stop the stream before changing the sample rate", driver.ErrBusy)
	}
	if !slices.Contains(d.rates, rate) {
		return fmt.Errorf("airspyhf: rate %d not listed by the unit %v", rate, d.rates)
	}
	if code := d.lib.setSampleRate(d.h, uint32(rate)); code != rcSuccess {
		return codeErr("airspyhf_set_samplerate", code)
	}
	d.rate = rate
	return nil
}

// SetGain: GainAuto = the HF AGC; GainStages = any of StageATT, StageLNA, StageAGC and StageThreshold. There is no
// calibrated overall gain in dB.
func (d *Device) SetGain(g driver.GainSpec) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	switch g.Mode {
	case driver.GainAuto:
		if code := d.lib.setAGC(d.h, true); code != rcSuccess {
			return codeErr("airspyhf_set_hf_agc", code)
		}
		d.agc = true
	case driver.GainStages:
		for k, v := range g.Stages {
			switch k {
			case StageATT:
				if v < 0 || v > attMaxDB {
					return fmt.Errorf("airspyhf: attenuation %v dB outside 0..%d", v, attMaxDB)
				}
			case StageLNA:
				if v < 0 || v > lnaDB {
					return fmt.Errorf("airspyhf: LNA %v dB outside 0..%d", v, lnaDB)
				}
			case StageAGC, StageThreshold:
				if v != 0 && v != 1 {
					return fmt.Errorf("airspyhf: %s %v is a switch (0 or 1)", k, v)
				}
			default:
				return fmt.Errorf("airspyhf: unknown gain stage %q (ATT, LNA, AGC, AGC_THRESHOLD)", k)
			}
		}
		if v, ok := g.Stages[StageThreshold]; ok {
			if code := d.lib.setAGCThreshold(d.h, v == 1); code != rcSuccess {
				return codeErr("airspyhf_set_hf_agc_threshold", code)
			}
			d.opts.AGCThresholdHigh = v == 1
		}
		agc, setAGC := g.Stages[StageAGC]
		att, setATT := g.Stages[StageATT]
		if setAGC || setATT {
			if code := d.lib.setAGC(d.h, setAGC && agc == 1); code != rcSuccess {
				return codeErr("airspyhf_set_hf_agc", code)
			}
			d.agc = setAGC && agc == 1
		}
		if v := att; setATT {
			if code := d.lib.setATT(d.h, uint8(math.Round(v/attStepDB))); code != rcSuccess {
				return codeErr("airspyhf_set_hf_att", code)
			}
			d.att = math.Round(v/attStepDB) * attStepDB
		}
		if v, ok := g.Stages[StageLNA]; ok {
			if code := d.lib.setLNA(d.h, v >= lnaDB/2); code != rcSuccess {
				return codeErr("airspyhf_set_hf_lna", code)
			}
			d.lna = v >= lnaDB/2
		}
	default:
		return driver.Unavailable("airspyhf: no calibrated overall dB gain; use the AGC or the ATT and LNA stages")
	}
	return nil
}

// SetPPM corrects the frequency on top of the calibration stored in the unit, which is not rewritten.
func (d *Device) SetPPM(ppm int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if ppm < -1000 || ppm > 1000 {
		return fmt.Errorf("airspyhf: ppm %d outside ±1000", ppm)
	}
	if code := d.lib.setCalibration(d.h, d.basePPB+int32(ppm)*1000); code != rcSuccess {
		return codeErr("airspyhf_set_calibration", code) // the library retunes by itself
	}
	if d.center.Load() != 0 {
		d.gen.Add(1)
	}
	return nil
}

// SetBiasTee switches the antenna feed on units and libraries that have it.
func (d *Device) SetBiasTee(on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if !d.biasTee {
		if !on {
			return nil
		}
		return driver.Unavailable("airspyhf: this unit or this libairspyhf cannot power the antenna")
	}
	if code := d.lib.setBiasTee(d.h, on); code != rcSuccess {
		return codeErr("airspyhf_set_bias_tee", code)
	}
	return nil
}

// Start registers the stream and calls airspyhf_start.
func (d *Device) Start(ctx context.Context, sink driver.Sink) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if d.started {
		return driver.ErrBusy
	}
	st, err := newStream(d, sink)
	if err != nil {
		return err
	}
	if code := d.lib.start(d.h, uintptr(st.slot)); code != rcSuccess {
		unregister(st.slot)
		return codeErr("airspyhf_start", code)
	}
	d.started = true
	d.st = st
	st.watch(ctx)
	return nil
}

// Err reports why the stream ended on its own (driver.ErrLost), or nil.
func (d *Device) Err() error {
	d.mu.Lock()
	st := d.st
	d.mu.Unlock()
	if st == nil {
		return nil
	}
	return st.Err()
}

// Done is closed when the stream has ended (nil before Start).
func (d *Device) Done() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.st == nil {
		return nil
	}
	return d.st.done
}

// LibraryDropped returns the samples libairspyhf reported as dropped.
func (d *Device) LibraryDropped() uint64 {
	d.mu.Lock()
	st := d.st
	d.mu.Unlock()
	if st == nil {
		return 0
	}
	return st.libDropped.Load()
}

// Close stops the stream (airspyhf_stop joins the library threads, so no callback runs afterwards) and closes the
// unit. Idempotent.
func (d *Device) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	st := d.st
	biasOn := d.biasTee
	d.mu.Unlock()
	if st != nil {
		st.stop()
	}
	if biasOn { // the feed must not stay on after the program let go of the unit
		d.lib.setBiasTee(d.h, false)
	}
	if code := d.lib.close(d.h); code != rcSuccess {
		return codeErr("airspyhf_close", code)
	}
	return nil
}
