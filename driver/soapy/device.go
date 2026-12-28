package soapy

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jmceara/fd-sdr/driver"
)

// Options configures Open.
type Options struct {
	LibPath string        // SoapySDR override: file or directory
	Args    string        // device args, e.g. "driver=rtlsdr,serial=00000001" or "driver=remote,remote=host:55132"
	Rate    int           // sample rate (0 = 2.048 MS/s)
	Format  driver.Format // FormatCS16 (default) or FormatCF32
	// BlockSamples is the number of complex samples per block (default 16384).
	BlockSamples int
	// BiasTeeKey is the module setting that switches the bias-tee
	// (SoapyRTLSDR and SoapyAirspy: "biastee"; empty = "biastee", or HackRF's "bias_tx" when the module has that one).
	BiasTeeKey string
	// BiasTee is the feed state written at open when the module knows the
	// key (default off).
	BiasTee bool
}

const (
	defaultRate         = 2048000
	defaultBlockSamples = 16384
	readTimeoutUs       = 100000
)

// Device is one SoapySDR device. It implements driver.Device.
type Device struct {
	lib  lib
	h    handle
	opts Options
	info driver.Info
	pool *driver.Pool

	mu        sync.Mutex
	rates     []int
	fmin      float64
	fmax      float64
	gains     []string
	direct    bool   // direct sampling on: the tuner's range does not apply
	hasBias   bool   // the module answers readSetting(BiasTeeKey)
	antenna   string // the port last selected; "" until SetAntenna
	rate      int
	width     float64 // of the receive filter as last set; 0 until then
	widthAuto bool    // it follows the sample rate
	started   bool
	closed    bool
	st        *stream
	tx        txState

	center atomic.Int64
	gen    atomic.Uint64
}

var (
	_ driver.Device          = (*Device)(nil)
	_ driver.BiasTeeReader   = (*Device)(nil)
	_ driver.BandwidthReader = (*Device)(nil)
)

var errClosed = errors.New("soapy: device closed")

// List enumerates devices of every installed SoapySDR module. Each ID is
// "soapy:" + the args that reopen it (Options.Args = strings.TrimPrefix(ID, "soapy:")).
func List(libPath string) ([]driver.Info, error) {
	l, err := loadLib(libPath)
	if err != nil {
		return nil, err
	}
	return list(l, ""), nil
}

// Enumerate is List with a filter (e.g. "driver=rtlsdr" or "remote=host").
func Enumerate(libPath, filter string) ([]driver.Info, error) {
	l, err := loadLib(libPath)
	if err != nil {
		return nil, err
	}
	return list(l, filter), nil
}

// findMu keeps one search at a time in the process. SoapySDR asks every module,
// and some of the libraries behind them (hamlib, of the audio module) set
// themselves up on the first call without a lock: two receivers that looked for
// devices at once ended the program with "Hash collision" or a crash.
var findMu sync.Mutex

func find(l lib, filter string) []map[string]string {
	findMu.Lock()
	defer findMu.Unlock()
	return l.enumerate(filter)
}

func list(l lib, filter string) []driver.Info {
	var out []driver.Info
	for _, kw := range find(l, filter) {
		out = append(out, infoOf(kw))
	}
	return out
}

// reopenArgs keeps the keys that identify a device, in a stable order.
func reopenArgs(kw map[string]string) string {
	var parts []string
	for _, k := range []string{"driver", "remote", "remote:driver", "serial"} {
		if v, ok := kw[k]; ok && v != "" {
			parts = append(parts, k+"="+v)
		}
	}
	if len(parts) <= 1 { // no serial: keep every key
		keys := make([]string, 0, len(kw))
		for k := range kw {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts = parts[:0]
		for _, k := range keys {
			if !strings.ContainsAny(kw[k], ",=") {
				parts = append(parts, k+"="+kw[k])
			}
		}
	}
	return strings.Join(parts, ",")
}

func infoOf(kw map[string]string) driver.Info {
	name := kw["label"]
	if name == "" {
		name = "SoapySDR " + kw["driver"]
	}
	return driver.Info{Driver: "soapy", ID: "soapy:" + reopenArgs(kw), Serial: kw["serial"], Name: name, Tuner: kw["tuner"]}
}

// Open loads SoapySDR (if needed) and makes the device.
func Open(o Options) (*Device, error) {
	l, err := loadLib(o.LibPath)
	if err != nil {
		return nil, err
	}
	return openWith(l, o)
}

func openWith(l lib, o Options) (*Device, error) {
	if o.Rate == 0 {
		o.Rate = defaultRate
	}
	if o.Format == 0 {
		o.Format = driver.FormatCS16
	}
	if o.Format != driver.FormatCS16 && o.Format != driver.FormatCF32 {
		return nil, fmt.Errorf("soapy: format %v not offered (cs16, cf32)", o.Format)
	}
	if o.BlockSamples == 0 {
		o.BlockSamples = defaultBlockSamples
	}
	ownName := false // no key asked for: the module's own name is looked up
	if o.BiasTeeKey == "" {
		o.BiasTeeKey = "biastee"
		ownName = true
	}
	o.Args = strings.TrimPrefix(o.Args, "soapy:")
	found := find(l, o.Args)
	if len(found) == 0 {
		return nil, fmt.Errorf("%w: no SoapySDR device matches %q", driver.ErrNotFound, o.Args)
	}
	findMu.Lock() // it searches again
	h, msg := l.make(o.Args)
	findMu.Unlock()
	if h == 0 {
		if strings.Contains(strings.ToLower(msg), "busy") || strings.Contains(strings.ToLower(msg), "claim") {
			return nil, fmt.Errorf("%w: SoapySDRDevice_make(%q): %s", driver.ErrBusy, o.Args, msg)
		}
		return nil, fmt.Errorf("soapy: SoapySDRDevice_make(%q): %s", o.Args, msg)
	}
	d := &Device{lib: l, h: h, opts: o, info: infoOf(found[0]), pool: driver.NewPool(o.BlockSamples * o.Format.BytesPerSample())}
	for _, r := range l.sampleRates(h) {
		d.rates = append(d.rates, int(math.Round(r)))
	}
	slices.Sort(d.rates)
	d.fmin, d.fmax = l.freqRange(h)
	d.gains = l.gainNames(h)
	if ownName && l.readSetting(h, o.BiasTeeKey) == "" && l.readSetting(h, biasTeeHackRF) != "" {
		o.BiasTeeKey, d.opts.BiasTeeKey = biasTeeHackRF, biasTeeHackRF
	}
	// A module that does not know the key answers "" (and ignores writes),
	// so the switch is offered only when it reads back a value.
	if l.readSetting(h, o.BiasTeeKey) != "" {
		d.hasBias = true
		if code := l.writeSetting(h, o.BiasTeeKey, boolText(o.BiasTee)); code != 0 {
			l.unmake(h)
			return nil, d.codeErr("writeSetting "+o.BiasTeeKey, code)
		}
	}
	if code := l.setSampleRate(h, float64(o.Rate)); code != 0 {
		l.unmake(h)
		return nil, d.codeErr("setSampleRate", code)
	}
	d.rate = o.Rate
	return d, nil
}

func (d *Device) codeErr(call string, code int32) error {
	msg := d.lib.lastError()
	return fmt.Errorf("soapy: %s returned %d: %s", call, code, msg)
}

// Pool exposes the block pool.
func (d *Device) Pool() *driver.Pool { return d.pool }

// Info identifies the device (ID "soapy:<args>").
func (d *Device) Info() driver.Info { return d.info }

// Capabilities as the module reports them. Gain stages are named; their
// ranges are not read (the C call returns a struct by value), so MinDB/MaxDB are 0.
func (d *Device) Capabilities() driver.Capabilities {
	d.mu.Lock()
	defer d.mu.Unlock()
	formats := []driver.Format{driver.FormatCS16, driver.FormatCF32}
	if d.opts.Format == driver.FormatCF32 {
		formats = []driver.Format{driver.FormatCF32, driver.FormatCS16}
	}
	stages := make([]driver.GainStage, 0, len(d.gains))
	for _, g := range d.gains {
		stages = append(stages, driver.GainStage{Name: g})
	}
	return driver.Capabilities{
		SampleRates: append([]int(nil), d.rates...),
		FreqMinHz:   int64(d.fmin),
		FreqMaxHz:   int64(d.fmax),
		Formats:     formats,
		GainStages:  stages,
		AutoGain:    true,
		BiasTee:     d.hasBias,
		PPM:         true,
	}
}

func (d *Device) check() error {
	if d.closed {
		return errClosed
	}
	return nil
}

// SetCenter tunes; the next block is marked Retuned.
func (d *Device) SetCenter(hz int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if !d.direct && d.fmax > 0 && (float64(hz) < d.fmin || float64(hz) > d.fmax) {
		return fmt.Errorf("soapy: %d Hz outside %.0f–%.0f Hz", hz, d.fmin, d.fmax)
	}
	if !d.tx.paused { // Otherwise it would move the transmission; the receiver goes there when it returns.
		if code := d.lib.setFrequency(d.h, float64(hz)); code != 0 {
			return d.codeErr("setFrequency", code)
		}
	}
	d.center.Store(hz)
	d.gen.Add(1)
	return nil
}

// SetSampleRate changes the rate; only while not streaming.
func (d *Device) SetSampleRate(rate int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if d.started {
		return fmt.Errorf("%w: stop the stream before changing the sample rate", driver.ErrBusy)
	}
	if code := d.lib.setSampleRate(d.h, float64(rate)); code != 0 {
		return d.codeErr("setSampleRate", code)
	}
	d.rate = rate
	if e, err := d.extLib(); err == nil && (d.width > 0 || d.widthAuto) {
		// Also the width chosen by hand: the library of the HackRF changes the filter with the rate.
		hz := d.width
		if d.widthAuto {
			hz = d.autoWidth(e, false)
		}
		if e.setBandwidth(d.h, false, hz) == 0 {
			d.width = hz
		}
	}
	return nil
}

// SetGain: auto = module AGC; dB = overall gain (manual mode first);
// stages = named elements in dB. GainIndex is not a SoapySDR concept.
func (d *Device) SetGain(g driver.GainSpec) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if d.tx.paused {
		return fmt.Errorf("%w: the radio is transmitting", driver.ErrBusy)
	}
	switch g.Mode {
	case driver.GainAuto:
		if code := d.lib.setGainMode(d.h, true); code != 0 {
			return d.codeErr("setGainMode", code)
		}
	case driver.GainDB:
		if code := d.lib.setGainMode(d.h, false); code != 0 {
			return d.codeErr("setGainMode", code)
		}
		if code := d.lib.setGain(d.h, g.DB); code != 0 {
			return d.codeErr("setGain", code)
		}
	case driver.GainStages:
		if code := d.lib.setGainMode(d.h, false); code != 0 {
			return d.codeErr("setGainMode", code)
		}
		names := make([]string, 0, len(g.Stages))
		for k := range g.Stages {
			if !slices.Contains(d.gains, k) {
				return fmt.Errorf("soapy: unknown gain element %q (have %v)", k, d.gains)
			}
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			if code := d.lib.setGainElement(d.h, k, g.Stages[k]); code != 0 {
				return d.codeErr("setGainElement "+k, code)
			}
		}
	default:
		return driver.Unavailable("soapy: gain presets are not a SoapySDR concept; use dB or stages")
	}
	return nil
}

// SetPPM sets the module's frequency correction.
func (d *Device) SetPPM(ppm int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if code := d.lib.setFreqCorrection(d.h, float64(ppm)); code != 0 {
		if code == errNotSupp {
			return driver.Unavailable("soapy: library has no setFrequencyCorrection")
		}
		return d.codeErr("setFrequencyCorrection", code)
	}
	return nil
}

// biasTeeHackRF is what the HackRF module calls its antenna feed.
const biasTeeHackRF = "bias_tx"

// SetBiasTee writes the module's bias-tee setting (Options.BiasTeeKey).
func (d *Device) SetBiasTee(on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if !d.hasBias {
		return driver.Unavailable("soapy: the module has no " + d.opts.BiasTeeKey + " setting")
	}
	if code := d.lib.writeSetting(d.h, d.opts.BiasTeeKey, boolText(on)); code != 0 {
		return d.codeErr("writeSetting "+d.opts.BiasTeeKey, code)
	}
	return nil
}

// SetAntenna selects the named receive antenna or input of the device ("RX", "LNAW", "Hi-Z"...; the module lists
// its own names). An unknown name is refused by the module.
func (d *Device) SetAntenna(name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if code := d.lib.setAntenna(d.h, name); code != 0 {
		return d.codeErr("setAntenna "+name, code)
	}
	d.antenna = name
	return nil
}

// WriteSetting writes one module setting (the key=value pairs SoapySDRUtil --probe lists, such as "rfnotch_ctrl"
// or "direct_samp"). A key the module does not know is ignored by most modules.
func (d *Device) WriteSetting(key, value string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if code := d.lib.writeSetting(d.h, key, value); code != 0 {
		return d.codeErr("writeSetting "+key, code)
	}
	if key == "direct_samp" { // HF below the tuner's minimum: the module keeps reporting the tuner range
		d.direct = value != "0"
	}
	return nil
}

// BiasTee reads the module's setting back (driver.BiasTeeReader). It is what
// the module reports, which for SoapyRTLSDR is its own copy of the last write.
func (d *Device) BiasTee() (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return false, err
	}
	if !d.hasBias {
		return false, driver.Unavailable("soapy: the module has no " + d.opts.BiasTeeKey + " setting")
	}
	v := strings.ToLower(d.lib.readSetting(d.h, d.opts.BiasTeeKey))
	return v == "true" || v == "1", nil
}

func boolText(on bool) string {
	if on {
		return "true"
	}
	return "false"
}

// Start sets up and activates an RX stream and starts the reader goroutine.
func (d *Device) Start(ctx context.Context, sink driver.Sink) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.check(); err != nil {
		return err
	}
	if d.started {
		return driver.ErrBusy
	}
	fmtName := streamFormat(d.opts.Format)
	st, err := d.openRx(fmtName)
	if err != nil {
		return err
	}
	s := &stream{d: d, sink: sink, pool: d.pool, rate: d.rate, format: d.opts.Format, handle: st,
		rd: d.lib.newReader(d.h, st), done: make(chan struct{}), lastGen: d.gen.Load()}
	ctx, s.cancel = context.WithCancel(ctx)
	d.started = true
	d.st = s
	go s.run(ctx)
	return nil
}

func streamFormat(f driver.Format) string {
	if f == driver.FormatCF32 {
		return "CF32"
	}
	return "CS16"
}

// openRx sets up a receive stream and starts it.
func (d *Device) openRx(format string) (uintptr, error) {
	st, msg := d.lib.setupStream(d.h, format)
	if st == 0 {
		return 0, fmt.Errorf("soapy: setupStream(%s): %s", format, msg)
	}
	if code := d.lib.activate(d.h, st); code != 0 {
		d.lib.closeStream(d.h, st)
		return 0, d.codeErr("activateStream", code)
	}
	return st, nil
}

// Err reports why the stream ended on its own (driver.ErrLost), or nil.
func (d *Device) Err() error {
	d.mu.Lock()
	st := d.st
	d.mu.Unlock()
	if st == nil {
		return nil
	}
	if p := st.err.Load(); p != nil {
		return *p
	}
	return nil
}

// Done is closed when the reader goroutine has ended (nil before Start).
func (d *Device) Done() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.st == nil {
		return nil
	}
	return d.st.done
}

// Overflows returns the overflow events readStream reported.
func (d *Device) Overflows() uint64 {
	d.mu.Lock()
	st := d.st
	d.mu.Unlock()
	if st == nil {
		return 0
	}
	return st.overflows.Load()
}

// Close stops the reader, deactivates and closes the stream and unmakes the
// device (SoapySDRDevice_unmake). Idempotent.
func (d *Device) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	st := d.st
	txCancel, txDone := d.tx.cancel, d.tx.done
	d.mu.Unlock()
	if txCancel != nil {
		txCancel()
		<-txDone
		d.lib.txSetGain(d.h, 0)
	}
	if st != nil {
		st.cancel()
		<-st.done
		if st.handle != 0 { // 0: it did not start again after a transmission.
			d.lib.deactivate(d.h, st.handle)
			d.lib.closeStream(d.h, st.handle)
		}
	}
	d.lib.unmake(d.h)
	return nil
}

// stream is the reader: readStream on a locked OS thread into pool blocks.
type stream struct {
	d       *Device
	sink    driver.Sink
	pool    *driver.Pool
	rate    int
	format  driver.Format
	handle  uintptr
	rd      reader
	seq     uint64
	lastGen uint64

	reading   sync.Mutex // held for each block, and while the stream is stopped and started again
	overflows atomic.Uint64
	err       atomic.Pointer[error]
	cancel    context.CancelFunc
	done      chan struct{}
}

func (s *stream) run(ctx context.Context) {
	defer close(s.done)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for ctx.Err() == nil {
		if !s.step() {
			return
		}
	}
}

// step reads one block; false ends the stream. Allocation-free.
func (s *stream) step() bool {
	s.reading.Lock()
	defer s.reading.Unlock()
	if s.handle == 0 {
		return false
	}
	bps := s.format.BytesPerSample()
	b := s.pool.Get()
	n := s.rd.read(b.Samples, bps, readTimeoutUs)
	switch {
	case n > 0:
		b.Samples = b.Samples[:int(n)*bps]
		now := time.Now().UnixNano()
		b.Format = s.format
		b.Seq = s.seq
		s.seq++
		b.CaptureNs = now - int64(n)*int64(time.Second)/int64(s.rate)
		b.Rate = s.rate
		b.Center = s.d.center.Load()
		gen := s.d.gen.Load()
		b.Retuned = gen != s.lastGen
		s.lastGen = gen
		s.sink.Push(b)
		return true
	case n == errTimeout || n == 0:
		b.Release()
		return true
	case n == errOverflow:
		b.Release()
		s.overflows.Add(1)
		s.seq++ // samples were lost: leave a gap
		return true
	}
	b.Release()
	err := fmt.Errorf("%w: readStream returned %d (%s)", driver.ErrLost, n, errName(n))
	s.err.CompareAndSwap(nil, &err)
	return false
}

func errName(n int32) string {
	switch n {
	case errStream:
		return "SOAPY_SDR_STREAM_ERROR"
	case errCorrupt:
		return "SOAPY_SDR_CORRUPTION"
	case errNotSupp:
		return "SOAPY_SDR_NOT_SUPPORTED"
	case errTime:
		return "SOAPY_SDR_TIME_ERROR"
	case errUnderflow:
		return "SOAPY_SDR_UNDERFLOW"
	}
	return "unknown"
}
