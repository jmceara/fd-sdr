// Ported from SatWebReceiver crates/swr-sdr-hal/src/drivers/rtlsdr/device.rs (relicensed under Apache-2.0 by its author).

package rtlsdr

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

// Options configures Open.
type Options struct {
	LibPath string // librtlsdr override: file or directory (empty = search order)
	Serial  string // open the unit with this serial (empty = Index)
	Index   int    // library index when Serial is empty
	Rate    int    // sample rate (default 2.048 MS/s)
	// BlockBytes is the size of one block and one read (a multiple of 512).
	// 0 = about blockTarget of samples (or the SetBlockDuration length) at
	// the rate the stream starts with, 64–320 KiB (BlockBytesFor): 64 KiB up
	// to 1.024 MS/s, 128 KiB at 2.048 MS/s. Fewer, larger blocks cost less
	// per second (callbacks, wake-ups, per-block work) for the same latency
	// in time.
	BlockBytes int
	BiasTee    bool // bias-tee on at open (default off)
	RTLAGC     bool // RTL2832 digital AGC, re-applied after every gain change
	TestMode   bool // 8-bit counter instead of samples (loss detection on the bench)
	// Mode selects the read path. ReadAsync (default): rtlsdr_read_async,
	// libusb keeps AsyncBuffers transfers queued, one purego callback.
	// ReadSync: rtlsdr_read_sync on a locked thread, one transfer in flight —
	// it lost samples on Windows x64 (2–14 counter slips per 30 s).
	Mode         ReadMode
	AsyncBuffers int // default 15
}

// ReadMode is the RTL-SDR read path (Options.Mode).
type ReadMode uint8

const (
	// ReadAsync uses rtlsdr_read_async (the default).
	ReadAsync ReadMode = iota
	// ReadSync uses rtlsdr_read_sync in a loop.
	ReadSync
)

const (
	minAutoBlock        = 64 * 1024
	maxAutoBlock        = 320 * 1024
	autoBlockStep       = 16 * 1024
	blockTarget         = 32 * time.Millisecond
	defaultAsyncBuffers = 15
	eepromFlagsOffset   = 7    // EEPROM byte with the IR-endpoint flag
	eepromIRFlag        = 0x02 // clear ⇒ the Blog library forces the bias-tee on
	// hfTop is the top of the HF range the RTL-SDR Blog library may sample
	// directly by itself: a tune from below it (the 0 Hz of a unit just opened
	// included) to above it can switch the input back to the tuner, which
	// re-initialises the tuner and drops a manual gain (see SetCenter).
	hfTop = 30_000_000
)

// Device is one open RTL-SDR unit. It implements driver.Device.
type Device struct {
	lib  lib
	h    handle
	opts Options
	info driver.Info
	pool *driver.Pool
	// block is the size of the blocks of pool and of every read: opts.BlockBytes,
	// or BlockBytesFor the rate and length when the stream last started.
	block    int
	blockDur time.Duration // SetBlockDuration (0 = blockTarget)

	mu         sync.Mutex // serialises control calls and lifecycle
	tuner      int32
	gains      []float64
	biasForced bool
	direct     int32
	gain       driver.GainSpec // the last gain SetGain applied (gainSet)
	gainSet    bool
	offsetOn   bool
	rate       int
	started    bool
	closed     bool
	st         *stream

	center atomic.Int64
	gen    atomic.Uint64 // bumped by every successful retune
	// tuneDoneNs is the wall time (UnixNano) the last retune finished: an asynchronous buffer that began capturing
	// before it still holds the previous tuning's samples.
	tuneDoneNs atomic.Int64
}

var (
	_ driver.Device        = (*Device)(nil)
	_ driver.BlockSizer    = (*Device)(nil)
	_ driver.DirectSampler = (*Device)(nil)
)

// Available reports whether librtlsdr loads with the default search (a failure
// is not cached, so installing the library makes it true without a restart).
func Available() bool {
	_, err := loadLib("")
	return err == nil
}

// List enumerates the units the library sees without opening them for
// streaming (rtlsdr_get_device_usb_strings). A unit held by another program
// on Windows has empty strings.
func List(libPath string) ([]driver.Info, error) {
	l, err := loadLib(libPath)
	if err != nil {
		return nil, err
	}
	return list(l), nil
}

func list(l lib) []driver.Info {
	n := l.deviceCount()
	out := make([]driver.Info, 0, n)
	for i := uint32(0); i < n; i++ {
		s, code := l.deviceUSBStrings(i)
		inf := infoOf(int(i), s)
		if code != 0 {
			inf.Name = "Unidentified RTL2832U (in use by another program or no permission)"
		}
		out = append(out, inf)
	}
	return out
}

func infoOf(index int, s usbStrings) driver.Info {
	id := "rtl-idx" + strconv.Itoa(index)
	if s.Serial != "" {
		id = "rtl-" + s.Serial
	}
	name := strings.TrimSpace(s.Manufacturer + " " + s.Product)
	if name == "" {
		name = "RTL2832U"
	}
	return driver.Info{Driver: "rtlsdr", ID: id, Serial: s.Serial, Name: name}
}

// Open loads librtlsdr (if needed) and opens a unit. A missing library is an
// ErrUnavailable-matching error; no unit is driver.ErrNotFound; a unit held
// elsewhere is driver.ErrBusy.
func Open(o Options) (*Device, error) {
	l, err := loadLib(o.LibPath)
	if err != nil {
		return nil, err
	}
	return openWith(l, o)
}

func openWith(l lib, o Options) (*Device, error) {
	if o.Rate == 0 {
		o.Rate = DefaultRate
	}
	if !validRate(o.Rate) {
		return nil, fmt.Errorf("rtlsdr: sample rate %d outside 225001–300000 and 900001–3200000", o.Rate)
	}
	if o.BlockBytes != 0 && (o.BlockBytes < 512 || o.BlockBytes%512 != 0) {
		return nil, fmt.Errorf("rtlsdr: block size %d is not a positive multiple of 512", o.BlockBytes)
	}
	if o.AsyncBuffers == 0 {
		o.AsyncBuffers = defaultAsyncBuffers
	}

	count := l.deviceCount()
	if count == 0 {
		return nil, fmt.Errorf("%w: no RTL-SDR unit", driver.ErrNotFound)
	}
	index := o.Index
	if o.Serial != "" {
		index = -1
		for i := uint32(0); i < count; i++ {
			if s, code := l.deviceUSBStrings(i); code == 0 && s.Serial == o.Serial {
				index = int(i)
				break
			}
		}
		if index < 0 {
			return nil, fmt.Errorf("%w: no RTL-SDR with serial %q", driver.ErrNotFound, o.Serial)
		}
	}
	if index < 0 || uint32(index) >= count {
		return nil, fmt.Errorf("%w: no RTL-SDR at index %d (%d present)", driver.ErrNotFound, index, count)
	}

	h, code := l.open(uint32(index))
	if code != 0 || h == 0 {
		return nil, codeErr("rtlsdr_open", code)
	}
	s, _ := l.usbStrings(h)
	if o.Serial != "" && s.Serial != o.Serial { // the list moved between enumerate and open
		l.close(h)
		return nil, fmt.Errorf("%w: unit at index %d now reports serial %q, not %q", driver.ErrNotFound, index, s.Serial, o.Serial)
	}
	d := &Device{lib: l, h: h, opts: o, info: infoOf(index, s), rate: o.Rate}

	// Bias-tee first, before any other setting (off unless configured).
	if l.hasBiasTee() {
		l.setBiasTee(h, o.BiasTee)
	}
	var flags [1]byte
	if l.readEEPROM(h, eepromFlagsOffset, flags[:]) >= 1 {
		d.biasForced = flags[0]&eepromIRFlag == 0
	}
	d.tuner = l.tunerType(h)
	d.info.Tuner = tunerName(d.tuner)
	if tenths, code := l.tunerGains(h); code == 0 {
		d.gains = gainTable(d.tuner, tenths)
	}
	if d.tuner == tunerUnknown {
		d.direct = 1 // the library opens a tuner-less unit on the I input
	}
	if code := l.setSampleRate(h, uint32(o.Rate)); code != 0 {
		l.close(h)
		return nil, codeErr("rtlsdr_set_sample_rate", code)
	}
	if got := l.sampleRate(h); got != 0 {
		d.rate = int(got)
	}
	if o.RTLAGC {
		l.setAGCMode(h, true)
	}
	if o.TestMode { // after the AGC: both write the same demodulator register
		l.setTestMode(h, true)
	}
	d.block = o.BlockBytes
	if d.block == 0 {
		d.block = BlockBytesFor(d.rate, blockTarget)
	}
	d.pool = driver.NewPool(d.block)
	return d, nil
}

// AutoBlockBytes is the block size BlockBytes 0 picks for a sample rate
// when no block length was set: BlockBytesFor(rate, 32 ms).
func AutoBlockBytes(rate int) int { return BlockBytesFor(rate, blockTarget) }

// BlockBytesFor is the block size BlockBytes 0 picks for a sample rate and
// a block length: that much interleaved 8-bit I/Q rounded up to 16 KiB,
// within 64–320 KiB.
func BlockBytesFor(rate int, dur time.Duration) int {
	b := int(int64(rate) * 2 * int64(dur) / int64(time.Second))
	b = (b + autoBlockStep - 1) / autoBlockStep * autoBlockStep
	return min(max(b, minAutoBlock), maxAutoBlock)
}

// SetBlockDuration sets the block length the next Start sizes its blocks for
// (driver.BlockSizer); 0 restores the default (32 ms). A stream already
// running keeps its blocks. No effect when Options.BlockBytes is set.
func (d *Device) SetBlockDuration(dur time.Duration) {
	d.mu.Lock()
	d.blockDur = max(dur, 0)
	d.mu.Unlock()
}

// applyAGC writes the RTL2832 AGC setting and, in test mode, re-applies the
// counter: rtlsdr_set_agc_mode and rtlsdr_set_testmode write the same
// demodulator register, so every AGC write silently ends test mode (seen on
// the bench: every byte read as a counter slip after SetGain). Caller holds d.mu.
func (d *Device) applyAGC(on bool) int32 {
	code := d.lib.setAGCMode(d.h, on)
	if code == 0 && d.opts.TestMode {
		code = d.lib.setTestMode(d.h, true)
	}
	return code
}

// codeErr maps a librtlsdr/libusb return code to the driver's errors.
func codeErr(call string, code int32) error {
	switch code {
	case rcNoDevice:
		return fmt.Errorf("%w: %s: LIBUSB_ERROR_NO_DEVICE", driver.ErrLost, call)
	case rcBusy:
		return fmt.Errorf("%w: %s: interface claimed by another program", driver.ErrBusy, call)
	case rcAccess:
		return fmt.Errorf("%w: %s: access denied (held by another program on Windows; on Linux install the udev rules)", driver.ErrBusy, call)
	case rcFailed:
		return fmt.Errorf("%w: %s failed (-1)", driver.ErrNotFound, call)
	}
	return fmt.Errorf("rtlsdr: %s returned %d", call, code)
}

var errClosed = errors.New("rtlsdr: device closed")

// Pool exposes the block pool (dropped counter, tests).
func (d *Device) Pool() *driver.Pool { return d.pool }

// Info identifies the unit.
func (d *Device) Info() driver.Info { return d.info }

// Capabilities lists what the unit can do (tuner, gain table, ranges).
func (d *Device) Capabilities() driver.Capabilities {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.capabilities()
}

// BiasTeeForced reports that the EEPROM forces the bias-tee on (RTL-SDR Blog library).
func (d *Device) BiasTeeForced() bool { return d.biasForced }

// SetCenter tunes the unit; the next block is marked Retuned.
func (d *Device) SetCenter(hz int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errClosed
	}
	lo, hi := freqRange(d.tuner, d.direct)
	if hz < lo || hz > hi {
		return fmt.Errorf("rtlsdr: %d Hz outside %d–%d Hz for this tuner/input", hz, lo, hi)
	}
	prev := d.center.Load()
	if code := d.lib.setCenterFreq(d.h, uint32(hz)); code != 0 {
		return codeErr("rtlsdr_set_center_freq", code)
	}
	d.center.Store(hz)
	d.gen.Add(1)
	d.tuneDoneNs.Store(time.Now().UnixNano())
	if prev < hfTop && hz >= hfTop {
		// The RTL-SDR Blog library samples directly by itself below the
		// tuner's range (a unit just opened sits at 0 Hz) and, tuning back
		// into it, re-initialises the tuner: a manual gain set before is
		// gone and the R82xx runs on its own AGC (measured: noise 20–37 dB
		// up and hunting). Apply it again.
		return d.reapplyGainLocked()
	}
	return nil
}

// reapplyGainLocked applies the last gain again after the library
// re-initialised the tuner (nothing before the first SetGain, nothing on the
// ADC inputs). Caller holds d.mu.
func (d *Device) reapplyGainLocked() error {
	if !d.gainSet || d.direct != 0 {
		return nil
	}
	return d.applyGainLocked(d.gain)
}

// SetSampleRate changes the rate; only while not streaming.
func (d *Device) SetSampleRate(rate int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errClosed
	}
	if d.started {
		return fmt.Errorf("%w: stop the stream before changing the sample rate", driver.ErrBusy)
	}
	if !validRate(rate) {
		return fmt.Errorf("rtlsdr: sample rate %d outside 225001–300000 and 900001–3200000", rate)
	}
	if code := d.lib.setSampleRate(d.h, uint32(rate)); code != 0 {
		return codeErr("rtlsdr_set_sample_rate", code)
	}
	d.rate = rate
	if got := d.lib.sampleRate(d.h); got != 0 {
		d.rate = int(got)
	}
	return nil
}

// SetGain applies auto (tuner AGC) or an overall dB gain snapped to the
// tuner's table. Order: manual mode → gain → RTL AGC as
// configured, because selecting manual mode resets the R82xx gain. The
// driver applies it again when the library re-initialises the tuner (the
// first tune out of HF, direct sampling switched off), so it may come before
// SetCenter.
func (d *Device) SetGain(g driver.GainSpec) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errClosed
	}
	if err := d.applyGainLocked(g); err != nil {
		return err
	}
	d.gain, d.gainSet = g, true
	return nil
}

// applyGainLocked writes a gain to the unit (SetGain without the
// bookkeeping). On an ADC input the tuner is out of the path: nothing is
// written to it and the gain waits for the return to the tuner. Caller holds d.mu.
func (d *Device) applyGainLocked(g driver.GainSpec) error {
	mode := g.Mode
	if d.direct != 0 && d.tuner != tunerUnknown && (mode == driver.GainAuto || mode == driver.GainDB) {
		mode = gainBypassed
	}
	switch mode {
	case gainBypassed:
	case driver.GainAuto:
		if code := d.lib.setTunerGainMode(d.h, false); code != 0 {
			return codeErr("rtlsdr_set_tuner_gain_mode", code)
		}
	case driver.GainDB:
		if len(d.gains) == 0 {
			return driver.Unavailable("rtlsdr: tuner " + tunerName(d.tuner) + " has no gain table")
		}
		if code := d.lib.setTunerGainMode(d.h, true); code != 0 {
			return codeErr("rtlsdr_set_tuner_gain_mode", code)
		}
		if code := d.lib.setTunerGain(d.h, nearestTenths(d.gains, g.DB)); code != 0 {
			return codeErr("rtlsdr_set_tuner_gain", code)
		}
	default:
		return driver.Unavailable("rtlsdr: only auto or one overall dB gain")
	}
	if code := d.applyAGC(d.opts.RTLAGC); code != 0 {
		return codeErr("rtlsdr_set_agc_mode", code)
	}
	return nil
}

// gainBypassed marks a gain that has no tuner to go to.
const gainBypassed driver.GainMode = 255

// SetRTLAGC switches the RTL2832 digital AGC (kept across later SetGain calls).
func (d *Device) SetRTLAGC(on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errClosed
	}
	if code := d.applyAGC(on); code != 0 {
		return codeErr("rtlsdr_set_agc_mode", code)
	}
	d.opts.RTLAGC = on
	return nil
}

// SetPPM sets the frequency correction; the library's -2 for an unchanged
// value is a success.
func (d *Device) SetPPM(ppm int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errClosed
	}
	if ppm < -1000 || ppm > 1000 {
		return fmt.Errorf("rtlsdr: ppm %d outside ±1000", ppm)
	}
	if code := d.lib.setFreqCorrection(d.h, int32(ppm)); code != 0 && code != rcRefused {
		return codeErr("rtlsdr_set_freq_correction", code)
	}
	return nil
}

// SetBiasTee switches GPIO 0. Switching it off is refused when the EEPROM
// forces it on.
func (d *Device) SetBiasTee(on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errClosed
	}
	if !d.lib.hasBiasTee() {
		return driver.Unavailable("rtlsdr: library has no rtlsdr_set_bias_tee (too old)")
	}
	if !on && d.biasForced {
		return driver.Unavailable("rtlsdr: bias-tee forced on by the unit's EEPROM")
	}
	if code := d.lib.setBiasTee(d.h, on); code != 0 {
		return codeErr("rtlsdr_set_bias_tee", code)
	}
	return nil
}

// SetDirectSampling selects the input: driver.DirectOff, DirectI or DirectQ
// (driver.DirectSampler). The RTL-SDR Blog library also switches by itself
// below the tuner's range; setting the input here does not depend on that.
func (d *Device) SetDirectSampling(mode int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errClosed
	}
	if mode < 0 || mode > 2 {
		return fmt.Errorf("rtlsdr: direct sampling mode %d not in 0..2", mode)
	}
	if code := d.lib.setDirectSampling(d.h, int32(mode)); code != 0 {
		return codeErr("rtlsdr_set_direct_sampling", code)
	}
	was := d.direct
	d.direct = int32(mode)
	if was != d.direct {
		d.gen.Add(1)
	}
	if was != 0 && mode == 0 {
		return d.reapplyGainLocked() // back on the tuner: the library re-initialised it
	}
	return nil
}

// DirectSamplingFor is the automatic input at a centre frequency (driver.DirectSampler).
func (d *Device) DirectSamplingFor(centerHz int64) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case d.tuner == tunerUnknown:
		return driver.DirectI // no tuner: the input the library opened
	case d.tuner == tunerR820T && centerHz < driver.DirectSamplingBelowHz:
		return driver.DirectQ
	}
	return driver.DirectOff
}

// DirectSampling reads the input back from the library, which may have switched it on its own.
func (d *Device) DirectSampling() (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, errClosed
	}
	v := d.lib.directSampling(d.h)
	if v < 0 {
		return 0, driver.Unavailable("rtlsdr: the library cannot report the input")
	}
	return int(v), nil
}

// SetOffsetTuning switches offset tuning (E4000/FC001x/FC2580 only).
func (d *Device) SetOffsetTuning(on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errClosed
	}
	if !offsetTuningAllowed(d.tuner) {
		return driver.Unavailable("rtlsdr: offset tuning not supported by tuner " + tunerName(d.tuner))
	}
	if code := d.lib.setOffsetTuning(d.h, on); code != 0 {
		return codeErr("rtlsdr_set_offset_tuning", code)
	}
	d.offsetOn = on
	return nil
}

// Start resets the USB buffer and launches the producer goroutine.
func (d *Device) Start(ctx context.Context, sink driver.Sink) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errClosed
	}
	if d.started {
		return driver.ErrBusy
	}
	if code := d.lib.resetBuffer(d.h); code != 0 {
		return codeErr("rtlsdr_reset_buffer", code)
	}
	if d.opts.BlockBytes == 0 { // the rate or the length may have changed since Open
		dur := d.blockDur
		if dur == 0 {
			dur = blockTarget
		}
		if b := BlockBytesFor(d.rate, dur); b != d.block {
			d.block, d.pool = b, driver.NewPool(b) // blocks still out go back to the old pool
		}
	}
	st, err := newStream(d, sink)
	if err != nil {
		return err
	}
	d.started = true
	d.st = st
	st.start(ctx)
	return nil
}

// Err reports why the stream ended on its own (driver.ErrLost-matching), or nil.
func (d *Device) Err() error {
	d.mu.Lock()
	st := d.st
	d.mu.Unlock()
	if st == nil {
		return nil
	}
	return st.Err()
}

// Done is closed when the stream goroutine has ended (nil before Start).
func (d *Device) Done() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.st == nil {
		return nil
	}
	return d.st.done
}

// Close stops the stream, waits for its goroutine and closes the unit. It is idempotent.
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
	if code := d.lib.close(d.h); code != 0 {
		return codeErr("rtlsdr_close", code)
	}
	return nil
}
