// Ported from SatWebReceiver crates/swr-sdr-hal/src/drivers/rtlsdr/{library,ffi}.rs (relicensed under Apache-2.0 by its author).

// Package rtlsdr drives RTL2832U dongles through librtlsdr (RTL-SDR Blog V1.4+
// or upstream osmocom) loaded at run time without cgo.
// Samples come from rtlsdr_read_sync on a goroutine locked to its OS thread
// (default) or from rtlsdr_read_async with one purego callback.
package rtlsdr

import (
	"sync"
	"unsafe"

	"github.com/jmceara/fd-sdr/driver/native"
)

// libSpec names librtlsdr per OS.
var libSpec = native.Spec{
	Name: "librtlsdr",
	Files: native.Names{
		Linux:   []string{"librtlsdr.so.0", "librtlsdr.so"},
		Windows: []string{"rtlsdr.dll"},
		Darwin:  []string{"librtlsdr.0.dylib", "librtlsdr.dylib"},
	},
	Hint: "install the RTL-SDR Blog library (Windows: Release.zip x64\\ into %LOCALAPPDATA%\\FD\\native; Linux: build the release tag with CMake)",
}

// Return codes the driver interprets (rtl-sdr.h, libusb.h).
const (
	rcFailed   = -1 // generic failure; rtlsdr_open: no unit at the index
	rcRefused  = -2 // call-specific refusal (same ppm, offset tuning on R82xx)
	rcAccess   = -3 // LIBUSB_ERROR_ACCESS: no permission / held by another program (Windows)
	rcNoDevice = -4 // LIBUSB_ERROR_NO_DEVICE: unit gone
	rcBusy     = -6 // LIBUSB_ERROR_BUSY: interface claimed by another program
	rcTimeout  = -7 // LIBUSB_ERROR_TIMEOUT
)

// Tuner types (enum rtlsdr_tuner).
const (
	tunerUnknown = iota
	tunerE4000
	tunerFC0012
	tunerFC0013
	tunerFC2580
	tunerR820T
	tunerR828D
)

func tunerName(t int32) string {
	switch t {
	case tunerE4000:
		return "E4000"
	case tunerFC0012:
		return "FC0012"
	case tunerFC0013:
		return "FC0013"
	case tunerFC2580:
		return "FC2580"
	case tunerR820T:
		return "R820T"
	case tunerR828D:
		return "R828D"
	}
	return "unknown"
}

type handle uintptr

type usbStrings struct{ Manufacturer, Product, Serial string }

// lib is the seam between the driver and librtlsdr: cLib calls the native
// library, the tests use a mock. Every method maps 1:1 to a C function.
type lib interface {
	deviceCount() uint32
	deviceUSBStrings(index uint32) (usbStrings, int32)
	open(index uint32) (handle, int32)
	close(h handle) int32
	usbStrings(h handle) (usbStrings, int32)
	readEEPROM(h handle, offset uint8, buf []byte) int32
	tunerType(h handle) int32
	tunerGains(h handle) ([]int32, int32)
	setSampleRate(h handle, rate uint32) int32
	sampleRate(h handle) uint32
	setCenterFreq(h handle, hz uint32) int32
	setFreqCorrection(h handle, ppm int32) int32
	setTunerGainMode(h handle, manual bool) int32
	setTunerGain(h handle, tenthsDB int32) int32
	setAGCMode(h handle, on bool) int32
	hasBiasTee() bool
	setBiasTee(h handle, on bool) int32
	setDirectSampling(h handle, mode int32) int32
	directSampling(h handle) int32 // negative when the library cannot tell
	setOffsetTuning(h handle, on bool) int32
	setTestMode(h handle, on bool) int32
	hasTunerBandwidth() bool
	setTunerBandwidth(h handle, hz uint32) int32
	resetBuffer(h handle) int32
	// newReader returns a per-stream synchronous reader (owns its argument slice).
	newReader(h handle) reader
	// readAsync blocks in rtlsdr_read_async until cancelAsync; each buffer goes to cb.
	readAsync(h handle, id uintptr, bufNum, bufLen uint32) int32
	cancelAsync(h handle) int32
}

// reader reads one block with rtlsdr_read_sync without allocating.
type reader interface {
	read(buf []byte) (n int, rc int32)
}

func b2i(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

// cLib binds the native functions.
type cLib struct {
	path string
	fn   struct {
		getDeviceCount, getDeviceUSBStrings, open, close, getUSBStrings, readEEPROM,
		getTunerType, getTunerGains, setSampleRate, getSampleRate, setCenterFreq,
		setFreqCorrection, setTunerGainMode, setTunerGain, setAGCMode, setBiasTee,
		setDirectSampling, getDirectSampling, setOffsetTuning, setTestMode, resetBuffer, readSync,
		readAsync, cancelAsync, setTunerBandwidth uintptr
	}
}

var (
	loadMu sync.Mutex
	loaded *cLib
)

// loadLib loads librtlsdr once per process (a library owning libusb threads
// is never unloaded). A failure is not cached: installing the library and
// retrying works without a restart.
func loadLib(override string) (lib, error) {
	loadMu.Lock()
	defer loadMu.Unlock()
	if loaded != nil {
		return loaded, nil
	}
	l, err := native.Open(libSpec, override)
	if err != nil {
		return nil, err
	}
	c := &cLib{path: l.Path}
	f := &c.fn
	if err := l.Bind([]native.Sym{
		{Name: "rtlsdr_get_device_count", Fn: &f.getDeviceCount},
		{Name: "rtlsdr_get_device_usb_strings", Fn: &f.getDeviceUSBStrings},
		{Name: "rtlsdr_open", Fn: &f.open},
		{Name: "rtlsdr_close", Fn: &f.close},
		{Name: "rtlsdr_get_usb_strings", Fn: &f.getUSBStrings},
		{Name: "rtlsdr_read_eeprom", Fn: &f.readEEPROM},
		{Name: "rtlsdr_get_tuner_type", Fn: &f.getTunerType},
		{Name: "rtlsdr_get_tuner_gains", Fn: &f.getTunerGains},
		{Name: "rtlsdr_set_sample_rate", Fn: &f.setSampleRate},
		{Name: "rtlsdr_get_sample_rate", Fn: &f.getSampleRate},
		{Name: "rtlsdr_set_center_freq", Fn: &f.setCenterFreq},
		{Name: "rtlsdr_set_freq_correction", Fn: &f.setFreqCorrection},
		{Name: "rtlsdr_set_tuner_gain_mode", Fn: &f.setTunerGainMode},
		{Name: "rtlsdr_set_tuner_gain", Fn: &f.setTunerGain},
		{Name: "rtlsdr_set_agc_mode", Fn: &f.setAGCMode},
		{Name: "rtlsdr_set_bias_tee", Fn: &f.setBiasTee, Optional: true}, // absent before osmocom 0.6
		{Name: "rtlsdr_set_direct_sampling", Fn: &f.setDirectSampling},
		{Name: "rtlsdr_get_direct_sampling", Fn: &f.getDirectSampling, Optional: true},
		{Name: "rtlsdr_set_offset_tuning", Fn: &f.setOffsetTuning},
		{Name: "rtlsdr_set_tuner_bandwidth", Fn: &f.setTunerBandwidth, Optional: true}, // absent before osmocom 0.6
		{Name: "rtlsdr_set_testmode", Fn: &f.setTestMode},
		{Name: "rtlsdr_reset_buffer", Fn: &f.resetBuffer},
		{Name: "rtlsdr_read_sync", Fn: &f.readSync},
		{Name: "rtlsdr_read_async", Fn: &f.readAsync},
		{Name: "rtlsdr_cancel_async", Fn: &f.cancelAsync},
	}); err != nil {
		return nil, err
	}
	loaded = c
	return c, nil
}

func rc(r uintptr) int32 { return int32(r) }

// usbStr is a heap buffer for the three 256-byte strings of
// rtlsdr_get_(device_)usb_strings.
type usbStr struct{ m, p, s [256]byte }

func (u *usbStr) strings() usbStrings {
	return usbStrings{Manufacturer: native.CStr(u.m[:]), Product: native.CStr(u.p[:]), Serial: native.CStr(u.s[:])}
}

func (c *cLib) deviceCount() uint32 { return uint32(native.Call(c.fn.getDeviceCount)) }

func (c *cLib) deviceUSBStrings(index uint32) (usbStrings, int32) {
	u := native.Out(new(usbStr))
	r := rc(native.Call(c.fn.getDeviceUSBStrings, uintptr(index),
		uintptr(unsafe.Pointer(&u.m)), uintptr(unsafe.Pointer(&u.p)), uintptr(unsafe.Pointer(&u.s))))
	return u.strings(), r
}

func (c *cLib) open(index uint32) (handle, int32) {
	out := native.Out(new(uintptr)) // heap out-parameter, see native.Out
	r := rc(native.Call(c.fn.open, uintptr(unsafe.Pointer(out)), uintptr(index)))
	return handle(*out), r
}

func (c *cLib) close(h handle) int32 { return rc(native.Call(c.fn.close, uintptr(h))) }

func (c *cLib) usbStrings(h handle) (usbStrings, int32) {
	u := native.Out(new(usbStr))
	r := rc(native.Call(c.fn.getUSBStrings, uintptr(h),
		uintptr(unsafe.Pointer(&u.m)), uintptr(unsafe.Pointer(&u.p)), uintptr(unsafe.Pointer(&u.s))))
	return u.strings(), r
}

func (c *cLib) readEEPROM(h handle, offset uint8, buf []byte) int32 {
	if len(buf) == 0 {
		return rcFailed
	}
	return rc(native.Call(c.fn.readEEPROM, uintptr(h), uintptr(unsafe.Pointer(native.Out(&buf[0]))), uintptr(offset), uintptr(len(buf))))
}

func (c *cLib) tunerType(h handle) int32 { return rc(native.Call(c.fn.getTunerType, uintptr(h))) }

func (c *cLib) tunerGains(h handle) ([]int32, int32) {
	n := rc(native.Call(c.fn.getTunerGains, uintptr(h), 0))
	if n <= 0 {
		return nil, n
	}
	g := make([]int32, n)
	r := rc(native.Call(c.fn.getTunerGains, uintptr(h), uintptr(unsafe.Pointer(native.Out(&g[0])))))
	if r <= 0 {
		return nil, r
	}
	return g[:min(int(r), len(g))], 0
}

func (c *cLib) setSampleRate(h handle, rate uint32) int32 {
	return rc(native.Call(c.fn.setSampleRate, uintptr(h), uintptr(rate)))
}

func (c *cLib) sampleRate(h handle) uint32 {
	return uint32(native.Call(c.fn.getSampleRate, uintptr(h)))
}

func (c *cLib) setCenterFreq(h handle, hz uint32) int32 {
	return rc(native.Call(c.fn.setCenterFreq, uintptr(h), uintptr(hz)))
}

func (c *cLib) setFreqCorrection(h handle, ppm int32) int32 {
	return rc(native.Call(c.fn.setFreqCorrection, uintptr(h), uintptr(ppm)))
}

func (c *cLib) setTunerGainMode(h handle, manual bool) int32 {
	return rc(native.Call(c.fn.setTunerGainMode, uintptr(h), b2i(manual)))
}

func (c *cLib) setTunerGain(h handle, tenths int32) int32 {
	return rc(native.Call(c.fn.setTunerGain, uintptr(h), uintptr(tenths)))
}

func (c *cLib) setAGCMode(h handle, on bool) int32 {
	return rc(native.Call(c.fn.setAGCMode, uintptr(h), b2i(on)))
}

func (c *cLib) hasBiasTee() bool { return c.fn.setBiasTee != 0 }

func (c *cLib) setBiasTee(h handle, on bool) int32 {
	if c.fn.setBiasTee == 0 {
		return rcFailed
	}
	return rc(native.Call(c.fn.setBiasTee, uintptr(h), b2i(on)))
}

func (c *cLib) directSampling(h handle) int32 {
	if c.fn.getDirectSampling == 0 {
		return -1
	}
	return rc(native.Call(c.fn.getDirectSampling, uintptr(h)))
}

func (c *cLib) setDirectSampling(h handle, mode int32) int32 {
	return rc(native.Call(c.fn.setDirectSampling, uintptr(h), uintptr(mode)))
}

func (c *cLib) setOffsetTuning(h handle, on bool) int32 {
	return rc(native.Call(c.fn.setOffsetTuning, uintptr(h), b2i(on)))
}

func (c *cLib) setTestMode(h handle, on bool) int32 {
	return rc(native.Call(c.fn.setTestMode, uintptr(h), b2i(on)))
}

func (c *cLib) hasTunerBandwidth() bool { return c.fn.setTunerBandwidth != 0 }

func (c *cLib) setTunerBandwidth(h handle, hz uint32) int32 {
	if c.fn.setTunerBandwidth == 0 {
		return rcFailed
	}
	return rc(native.Call(c.fn.setTunerBandwidth, uintptr(h), uintptr(hz)))
}

func (c *cLib) resetBuffer(h handle) int32 { return rc(native.Call(c.fn.resetBuffer, uintptr(h))) }

func (c *cLib) readAsync(h handle, id uintptr, bufNum, bufLen uint32) int32 {
	return rc(native.Call(c.fn.readAsync, uintptr(h), asyncCallback(), id, uintptr(bufNum), uintptr(bufLen)))
}

func (c *cLib) cancelAsync(h handle) int32 { return rc(native.Call(c.fn.cancelAsync, uintptr(h))) }

// cReader is the allocation-free rtlsdr_read_sync caller: its argument slice
// and n_read live on the heap for the life of the stream.
type cReader struct {
	fn    uintptr
	h     handle
	nRead int32
	args  []uintptr
}

func (c *cLib) newReader(h handle) reader {
	r := &cReader{fn: c.fn.readSync, h: h, args: make([]uintptr, 4)}
	return r
}

func (r *cReader) read(buf []byte) (int, int32) {
	r.nRead = 0
	r.args[0] = uintptr(r.h)
	r.args[1] = uintptr(unsafe.Pointer(&buf[0]))
	r.args[2] = uintptr(len(buf))
	r.args[3] = uintptr(unsafe.Pointer(&r.nRead))
	code := rc(native.CallArgs(r.fn, r.args))
	return int(r.nRead), code
}

// LibSpec describes the native library of this driver (its file names per operating system), for the diagnostics.
func LibSpec() native.Spec { return libSpec }
