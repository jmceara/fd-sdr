// Ported from SatWebReceiver crates/swr-sdr-hal/src/drivers/airspy/{device,capabilities}.rs (relicensed under Apache-2.0 by its author).

package airspy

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
	LibPath string        // libairspy override: file or directory
	Serial  string        // 16 hex digits (empty = Index)
	Index   int           // position in airspy_list_devices when Serial is empty
	Rate    int           // one of the rates the unit lists (0 = the lowest listed)
	Format  driver.Format // FormatCS16 (default, AIRSPY_SAMPLE_INT16_IQ) or FormatCF32
	// Preset selects what GainIndex means: "linearity" (default) or "sensitivity".
	Preset  string
	BiasTee bool // rf bias on at open (default off)
	// NoPacking keeps 12-bit USB packing off even when the firmware supports it.
	NoPacking bool
	// BlockBytes is the block size (default 262144 = one 65536-sample cs16 transfer).
	BlockBytes int
}

const defaultBlockBytes = 65536 * 4

// Stage names of GainStages (index values, no calibrated dB scale).
const (
	StageLNA   = "LNA"
	StageMixer = "MIX"
	StageVGA   = "VGA"
)

// Device is one open Airspy. It implements driver.Device.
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
	packing  bool
	ppm      int
	stages   [3]uint8 // LNA, MIX, VGA last commanded
	lnaAGC   bool
	mixerAGC bool
	preset   int // last preset commanded
	started  bool
	closed   bool
	st       *stream

	center atomic.Int64
	gen    atomic.Uint64
}

var (
	_ driver.Device        = (*Device)(nil)
	_ driver.BiasTeeReader = (*Device)(nil)
)

var errClosed = errors.New("airspy: device closed")

// Available reports whether libairspy loads with the default search (a failure
// is not cached, so installing the library makes it true without a restart).
func Available() bool {
	_, err := loadLib("")
	return err == nil
}

// List enumerates units by serial without opening them.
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
		return nil, codeErr("airspy_list_devices", code)
	}
	out := make([]driver.Info, 0, len(serials))
	for _, s := range serials {
		out = append(out, driver.Info{Driver: "airspy", ID: "airspy-" + serialHex(s), Serial: serialHex(s), Name: "Airspy"})
	}
	return out, nil
}

func serialHex(s uint64) string { return fmt.Sprintf("%016X", s) }

// Open loads libairspy (if needed) and opens a unit.
func Open(o Options) (*Device, error) {
	l, err := loadLib(o.LibPath)
	if err != nil {
		return nil, err
	}
	return openWith(l, o)
}

func openWith(l lib, o Options) (*Device, error) {
	if o.Format == 0 {
		o.Format = driver.FormatCS16
	}
	if o.Format != driver.FormatCS16 && o.Format != driver.FormatCF32 {
		return nil, fmt.Errorf("airspy: format %v not offered (cs16, cf32)", o.Format)
	}
	if o.Preset == "" {
		o.Preset = "linearity"
	}
	if o.Preset != "linearity" && o.Preset != "sensitivity" {
		return nil, fmt.Errorf("airspy: gain preset %q (linearity, sensitivity)", o.Preset)
	}
	if o.BlockBytes == 0 {
		o.BlockBytes = defaultBlockBytes
	}
	if o.BlockBytes < 1024 || o.BlockBytes%o.Format.BytesPerSample() != 0 {
		return nil, fmt.Errorf("airspy: block size %d", o.BlockBytes)
	}

	serials, code := l.listDevices()
	if code < 0 {
		return nil, codeErr("airspy_list_devices", code)
	}
	var serial uint64
	switch {
	case o.Serial != "":
		v, err := strconv.ParseUint(o.Serial, 16, 64)
		if err != nil {
			return nil, fmt.Errorf("airspy: serial %q is not hexadecimal", o.Serial)
		}
		serial = v
	case o.Index >= 0 && o.Index < len(serials):
		serial = serials[o.Index]
	default:
		return nil, fmt.Errorf("%w: no Airspy at index %d (%d listed)", driver.ErrNotFound, o.Index, len(serials))
	}

	h, code := l.openSN(serial)
	if code != rcSuccess || h == 0 {
		if code == rcNotFound {
			if slices.Contains(serials, serial) { // listed but not claimable
				return nil, fmt.Errorf("%w: Airspy %s is in use by another program", driver.ErrBusy, serialHex(serial))
			}
			return nil, fmt.Errorf("%w: no Airspy with serial %s (Windows also hides a unit another program holds)", driver.ErrNotFound, serialHex(serial))
		}
		return nil, codeErr("airspy_open_sn", code)
	}
	d := &Device{lib: l, h: h, opts: o, pool: driver.NewPool(o.BlockBytes)}
	fail := func(err error) (*Device, error) { l.close(h); return nil, err }

	// Bias-tee first, before any other setting.
	if code := l.setRFBias(h, o.BiasTee); code != rcSuccess {
		return fail(codeErr("airspy_set_rf_bias", code))
	}
	id, _ := l.boardID(h)
	fw, _ := l.version(h)
	d.firmware = cleanText(fw)
	name := model(id, d.firmware)
	if name == "" {
		name = "Unrecognized libairspy unit (board " + cleanText(l.boardName(id)) + ", " + d.firmware + ")"
	}
	d.info = driver.Info{Driver: "airspy", ID: "airspy-" + serialHex(serial), Serial: serialHex(serial), Name: name, Tuner: "R820T2"}

	rates, code := l.sampleRates(h)
	if code != rcSuccess || len(rates) == 0 {
		return fail(codeErr("airspy_get_samplerates", code))
	}
	for _, r := range rates {
		d.rates = append(d.rates, int(r))
	}
	slices.Sort(d.rates)
	if o.Rate == 0 {
		o.Rate = d.rates[0]
	}
	if !slices.Contains(d.rates, o.Rate) {
		return fail(fmt.Errorf("airspy: rate %d not listed by the unit %v", o.Rate, d.rates))
	}
	st := int32(sampleInt16IQ)
	if o.Format == driver.FormatCF32 {
		st = sampleFloat32IQ
	}
	if code := l.setSampleType(h, st); code != rcSuccess {
		return fail(codeErr("airspy_set_sample_type", code))
	}
	if code := l.setSampleRate(h, uint32(o.Rate)); code != rcSuccess {
		return fail(codeErr("airspy_set_samplerate", code))
	}
	d.rate = o.Rate
	// Packing on when the firmware supports it (rc6+); an unknown version tries it.
	if rcN := firmwareRC(d.firmware); !o.NoPacking && (rcN < 0 || rcN >= packingMinRC) {
		d.packing = l.setPacking(h, true) == rcSuccess
	}
	d.opts = o
	return d, nil
}

// codeErr maps a libairspy return code to the driver's errors.
func codeErr(call string, code int32) error {
	switch code {
	case rcBusy:
		return fmt.Errorf("%w: %s: busy", driver.ErrBusy, call)
	case rcNotFound:
		return fmt.Errorf("%w: %s: not found", driver.ErrNotFound, call)
	case rcLibUSB, rcStreamingStopped, rcStreamingThread:
		return fmt.Errorf("%w: %s returned %s", driver.ErrLost, call, codeName(code))
	}
	return fmt.Errorf("airspy: %s returned %s", call, codeName(code))
}

func codeName(code int32) string {
	switch code {
	case rcInvalidParam:
		return "AIRSPY_ERROR_INVALID_PARAM"
	case rcNotFound:
		return "AIRSPY_ERROR_NOT_FOUND"
	case rcBusy:
		return "AIRSPY_ERROR_BUSY"
	case rcNoMem:
		return "AIRSPY_ERROR_NO_MEM"
	case rcUnsupported:
		return "AIRSPY_ERROR_UNSUPPORTED"
	case rcLibUSB:
		return "AIRSPY_ERROR_LIBUSB"
	case rcThread:
		return "AIRSPY_ERROR_THREAD"
	case rcStreamingThread:
		return "AIRSPY_ERROR_STREAMING_THREAD_ERR"
	case rcStreamingStopped:
		return "AIRSPY_ERROR_STREAMING_STOPPED"
	case rcOther:
		return "AIRSPY_ERROR_OTHER"
	}
	return strconv.Itoa(int(code))
}

// Pool exposes the block pool.
func (d *Device) Pool() *driver.Pool { return d.pool }

// Info identifies the unit (Name: "Airspy Mini", "Airspy R0/R2" or unrecognized).
func (d *Device) Info() driver.Info { return d.info }

// Firmware returns the firmware version string.
func (d *Device) Firmware() string { return d.firmware }

// Packing reports whether 12-bit USB packing is on.
func (d *Device) Packing() bool { return d.packing }

// Capabilities lists the unit's own rates, the formats, the gain stages
// (index values) and the presets (GainIndex 0..21).
func (d *Device) Capabilities() driver.Capabilities {
	d.mu.Lock()
	defer d.mu.Unlock()
	formats := []driver.Format{driver.FormatCS16, driver.FormatCF32}
	if d.opts.Format == driver.FormatCF32 {
		formats = []driver.Format{driver.FormatCF32, driver.FormatCS16}
	}
	hi := int64(1700000000)
	if model(0, d.firmware) == "" {
		hi = 1750000000 // the range airspy.h documents for airspy_set_freq
	}
	return driver.Capabilities{
		SampleRates: append([]int(nil), d.rates...),
		FreqMinHz:   24000000,
		FreqMaxHz:   hi,
		Formats:     formats,
		GainStages: []driver.GainStage{
			{Name: StageLNA, MinDB: 0, MaxDB: 14, StepDB: 1},
			{Name: StageMixer, MinDB: 0, MaxDB: 15, StepDB: 1},
			{Name: StageVGA, MinDB: 0, MaxDB: 15, StepDB: 1},
		},
		AutoGain: true,
		BiasTee:  true,
		PPM:      true,
	}
}

func (d *Device) check() error {
	if d.closed {
		return errClosed
	}
	return nil
}

// tuneHz applies the software ppm correction (libairspy has no correction call).
func tuneHz(hz int64, ppm int) uint32 {
	return uint32(math.Round(float64(hz) * (1 + float64(ppm)*1e-6)))
}

// SetCenter tunes the unit; the next block is marked Retuned.
func (d *Device) SetCenter(hz int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if hz < 24000000 || hz > 1750000000 {
		return fmt.Errorf("airspy: %d Hz outside 24–1750 MHz", hz)
	}
	if code := d.lib.setFreq(d.h, tuneHz(hz, d.ppm)); code != rcSuccess {
		return codeErr("airspy_set_freq", code)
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
		return fmt.Errorf("airspy: rate %d not listed by the unit %v", rate, d.rates)
	}
	if code := d.lib.setSampleRate(d.h, uint32(rate)); code != rcSuccess {
		return codeErr("airspy_set_samplerate", code)
	}
	d.rate = rate
	return nil
}

// SetGain: GainAuto = LNA+mixer AGC; GainIndex = linearity/sensitivity preset
// 0..21 (the library switches the AGC off); GainStages = LNA/MIX/VGA indexes
// with the AGC off. There is no calibrated overall dB gain.
func (d *Device) SetGain(g driver.GainSpec) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	l, h := d.lib, d.h
	switch g.Mode {
	case driver.GainAuto:
		if code := l.setLNAAGC(h, true); code != rcSuccess {
			return codeErr("airspy_set_lna_agc", code)
		}
		if code := l.setMixerAGC(h, true); code != rcSuccess {
			return codeErr("airspy_set_mixer_agc", code)
		}
		d.lnaAGC, d.mixerAGC = true, true
	case driver.GainIndex:
		if g.Index < 0 || g.Index > 21 {
			return fmt.Errorf("airspy: %s preset %d outside 0..21", d.opts.Preset, g.Index)
		}
		set, name := l.setLinearityGain, "airspy_set_linearity_gain"
		if d.opts.Preset == "sensitivity" {
			set, name = l.setSensitivityGain, "airspy_set_sensitivity_gain"
		}
		if code := set(h, uint8(g.Index)); code != rcSuccess {
			return codeErr(name, code)
		}
		d.lnaAGC, d.mixerAGC = false, false
		d.preset = g.Index
	case driver.GainStages:
		next := d.stages
		for k, v := range g.Stages {
			i, max := stageIndex(k)
			if i < 0 {
				return fmt.Errorf("airspy: unknown gain stage %q (LNA, MIX, VGA)", k)
			}
			if v < 0 || v > float64(max) {
				return fmt.Errorf("airspy: %s %v outside 0..%d", k, v, max)
			}
			next[i] = uint8(math.Round(v))
		}
		if code := l.setLNAAGC(h, false); code != rcSuccess {
			return codeErr("airspy_set_lna_agc", code)
		}
		if code := l.setMixerAGC(h, false); code != rcSuccess {
			return codeErr("airspy_set_mixer_agc", code)
		}
		if code := l.setLNAGain(h, next[0]); code != rcSuccess {
			return codeErr("airspy_set_lna_gain", code)
		}
		if code := l.setMixerGain(h, next[1]); code != rcSuccess {
			return codeErr("airspy_set_mixer_gain", code)
		}
		if code := l.setVGAGain(h, next[2]); code != rcSuccess {
			return codeErr("airspy_set_vga_gain", code)
		}
		d.stages = next
		d.lnaAGC, d.mixerAGC = false, false
	default:
		return driver.Unavailable("airspy: no calibrated overall dB gain; use a preset (GainIndex) or stages")
	}
	return nil
}

func stageIndex(name string) (int, int) {
	switch name {
	case StageLNA:
		return 0, 14 // the library clamps the LNA at 14
	case StageMixer:
		return 1, 15
	case StageVGA:
		return 2, 15
	}
	return -1, 0
}

// SetPPM corrects the tuned frequency in software and retunes.
func (d *Device) SetPPM(ppm int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if ppm < -1000 || ppm > 1000 {
		return fmt.Errorf("airspy: ppm %d outside ±1000", ppm)
	}
	d.ppm = ppm
	if c := d.center.Load(); c != 0 {
		if code := d.lib.setFreq(d.h, tuneHz(c, ppm)); code != rcSuccess {
			return codeErr("airspy_set_freq", code)
		}
		d.gen.Add(1)
	}
	return nil
}

// SetBiasTee switches the rf bias (4.5 V).
func (d *Device) SetBiasTee(on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if code := d.lib.setRFBias(d.h, on); code != rcSuccess {
		return codeErr("airspy_set_rf_bias", code)
	}
	return nil
}

// BiasTee reads the rf bias state back from the board's GPIO (driver.BiasTeeReader).
func (d *Device) BiasTee() (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return false, err
	}
	on, code := d.lib.rfBias(d.h)
	if code == rcUnsupported {
		return false, driver.Unavailable("airspy: library has no airspy_gpio_read")
	}
	if code != rcSuccess {
		return false, codeErr("airspy_gpio_read", code)
	}
	return on, nil
}

// Start registers the stream and calls airspy_start_rx.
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
	if code := d.lib.startRx(d.h, uintptr(st.slot)); code != rcSuccess {
		unregister(st.slot)
		return codeErr("airspy_start_rx", code)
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

// LibraryDropped returns the samples libairspy reported as dropped.
func (d *Device) LibraryDropped() uint64 {
	d.mu.Lock()
	st := d.st
	d.mu.Unlock()
	if st == nil {
		return 0
	}
	return st.libDropped.Load()
}

// Close stops the stream (airspy_stop_rx joins the library threads, so no
// callback runs afterwards) and closes the unit. Idempotent.
func (d *Device) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	st := d.st
	d.mu.Unlock()
	if st != nil {
		st.stop()
	}
	if code := d.lib.close(d.h); code != rcSuccess {
		return codeErr("airspy_close", code)
	}
	return nil
}
