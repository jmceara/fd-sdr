// Package airspyhf drives the Airspy HF+ family (HF+, Discovery, Dual Port, Ranger) through libairspyhf
// (BSD-3-Clause) loaded at run time without cgo. It is a different library from libairspy (R2, Mini).
// Samples arrive on a libairspyhf thread through one purego callback that only copies into pool blocks.
package airspyhf

import (
	"strings"
	"sync"
	"unsafe"

	"github.com/jmceara/fd-sdr/driver/native"
)

var libSpec = native.Spec{
	Name: "libairspyhf",
	Files: native.Names{
		Linux:   []string{"libairspyhf.so.1", "libairspyhf.so.0", "libairspyhf.so"},
		Windows: []string{"airspyhf.dll"},
		Darwin:  []string{"libairspyhf.1.dylib", "libairspyhf.dylib"},
	},
	// the Debian build (1.6.8) calls sincos without depending on libm
	Preload: native.Names{Linux: []string{"libm.so.6"}},
	Hint:    "install libairspyhf (Linux: apt install libairspyhf1; Windows: put the 64-bit airspyhf.dll and libusb-1.0.dll into %LOCALAPPDATA%\\FD\\native)",
}

// Return codes (enum airspyhf_error of airspyhf.h).
const (
	rcSuccess     = 0
	rcError       = -1
	rcUnsupported = -2
)

const (
	transferCtxOff   = 8  // airspyhf_transfer_t: device*, ctx*, samples*, int sample_count, uint64 dropped_samples
	transferSamples  = 16 //
	transferCountOff = 24 //
	transferDropOff  = 32 //
	maxText          = 64 // MAX_VERSION_STRING_SIZE
	maxRates         = 64
)

type handle uintptr

// lib is the seam between the driver and libairspyhf (mocked in tests).
type lib interface {
	listDevices() ([]uint64, int32)
	openSN(serial uint64) (handle, int32)
	close(h handle) int32
	sampleRates(h handle) ([]uint32, int32)
	setSampleRate(h handle, rate uint32) int32
	start(h handle, id uintptr) int32
	stop(h handle) int32
	isStreaming(h handle) bool
	version(h handle) (string, int32)
	setFreq(h handle, hz uint32) int32
	calibration(h handle) (int32, int32)
	setCalibration(h handle, ppb int32) int32
	setAGC(h handle, on bool) int32
	setAGCThreshold(h handle, high bool) int32
	setATT(h handle, index uint8) int32
	setLNA(h handle, on bool) int32
	biasTeeCount(h handle) (int32, int32)
	setBiasTee(h handle, on bool) int32
}

type cLib struct {
	fn struct {
		list, openSN, close, getRates, setRate, start, stop, isStreaming, version, setFreq,
		getCal, setCal, agc, agcThreshold, att, lna, biasCount, setBias uintptr
	}
}

var (
	loadMu sync.Mutex
	loaded *cLib
)

// loadLib loads libairspyhf once per process; failures are not cached.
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
	c := &cLib{}
	f := &c.fn
	if err := l.Bind([]native.Sym{
		{Name: "airspyhf_list_devices", Fn: &f.list},
		{Name: "airspyhf_open_sn", Fn: &f.openSN},
		{Name: "airspyhf_close", Fn: &f.close},
		{Name: "airspyhf_get_samplerates", Fn: &f.getRates},
		{Name: "airspyhf_set_samplerate", Fn: &f.setRate},
		{Name: "airspyhf_start", Fn: &f.start},
		{Name: "airspyhf_stop", Fn: &f.stop},
		{Name: "airspyhf_is_streaming", Fn: &f.isStreaming},
		{Name: "airspyhf_set_freq", Fn: &f.setFreq},
		{Name: "airspyhf_get_calibration", Fn: &f.getCal},
		{Name: "airspyhf_set_calibration", Fn: &f.setCal},
		{Name: "airspyhf_set_hf_agc", Fn: &f.agc},
		{Name: "airspyhf_set_hf_agc_threshold", Fn: &f.agcThreshold},
		{Name: "airspyhf_set_hf_att", Fn: &f.att},
		{Name: "airspyhf_set_hf_lna", Fn: &f.lna},
		{Name: "airspyhf_version_string_read", Fn: &f.version, Optional: true},
		// the antenna feed arrived after the 1.6.8 release
		{Name: "airspyhf_get_bias_tee_count", Fn: &f.biasCount, Optional: true},
		{Name: "airspyhf_set_bias_tee", Fn: &f.setBias, Optional: true},
	}); err != nil {
		return nil, err
	}
	loaded = c
	return c, nil
}

func rc(r uintptr) int32 { return int32(r) }

func b2u(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

func (c *cLib) listDevices() ([]uint64, int32) {
	n := rc(native.Call(c.fn.list, 0, 0))
	if n <= 0 {
		return nil, n
	}
	s := make([]uint64, n)
	got := rc(native.Call(c.fn.list, uintptr(unsafe.Pointer(native.Out(&s[0]))), uintptr(n)))
	if got < 0 {
		return nil, got
	}
	return s[:min(int(got), len(s))], rcSuccess
}

func (c *cLib) openSN(serial uint64) (handle, int32) {
	out := native.Out(new(uintptr)) // heap out-parameter, see native.Out
	r := rc(native.Call(c.fn.openSN, uintptr(unsafe.Pointer(out)), uintptr(serial)))
	return handle(*out), r
}

func (c *cLib) close(h handle) int32 { return rc(native.Call(c.fn.close, uintptr(h))) }

func (c *cLib) sampleRates(h handle) ([]uint32, int32) {
	n := native.Out(new(uint32))
	if r := rc(native.Call(c.fn.getRates, uintptr(h), uintptr(unsafe.Pointer(n)), 0)); r != rcSuccess {
		return nil, r
	}
	if *n == 0 || *n > maxRates {
		return nil, rcError
	}
	s := make([]uint32, *n)
	r := rc(native.Call(c.fn.getRates, uintptr(h), uintptr(unsafe.Pointer(native.Out(&s[0]))), uintptr(len(s))))
	return s, r
}

func (c *cLib) setSampleRate(h handle, r uint32) int32 {
	return rc(native.Call(c.fn.setRate, uintptr(h), uintptr(r)))
}

func (c *cLib) start(h handle, id uintptr) int32 {
	return rc(native.Call(c.fn.start, uintptr(h), transferCallback(), id))
}

func (c *cLib) stop(h handle) int32 { return rc(native.Call(c.fn.stop, uintptr(h))) }

func (c *cLib) isStreaming(h handle) bool { return rc(native.Call(c.fn.isStreaming, uintptr(h))) == 1 }

func (c *cLib) version(h handle) (string, int32) {
	if c.fn.version == 0 {
		return "", rcUnsupported
	}
	buf := make([]byte, maxText)
	r := rc(native.Call(c.fn.version, uintptr(h), uintptr(unsafe.Pointer(native.Out(&buf[0]))), uintptr(len(buf))))
	return native.CStr(buf), r
}

func (c *cLib) setFreq(h handle, hz uint32) int32 {
	return rc(native.Call(c.fn.setFreq, uintptr(h), uintptr(hz)))
}

func (c *cLib) calibration(h handle) (int32, int32) {
	v := native.Out(new(int32))
	r := rc(native.Call(c.fn.getCal, uintptr(h), uintptr(unsafe.Pointer(v))))
	return *v, r
}

func (c *cLib) setCalibration(h handle, ppb int32) int32 {
	return rc(native.Call(c.fn.setCal, uintptr(h), uintptr(ppb)))
}

func (c *cLib) setAGC(h handle, on bool) int32 {
	return rc(native.Call(c.fn.agc, uintptr(h), b2u(on)))
}

func (c *cLib) setAGCThreshold(h handle, high bool) int32 {
	return rc(native.Call(c.fn.agcThreshold, uintptr(h), b2u(high)))
}

func (c *cLib) setATT(h handle, index uint8) int32 {
	return rc(native.Call(c.fn.att, uintptr(h), uintptr(index)))
}

func (c *cLib) setLNA(h handle, on bool) int32 {
	return rc(native.Call(c.fn.lna, uintptr(h), b2u(on)))
}

func (c *cLib) biasTeeCount(h handle) (int32, int32) {
	if c.fn.biasCount == 0 || c.fn.setBias == 0 {
		return 0, rcUnsupported
	}
	v := native.Out(new(int32))
	r := rc(native.Call(c.fn.biasCount, uintptr(h), uintptr(unsafe.Pointer(v))))
	return *v, r
}

func (c *cLib) setBiasTee(h handle, on bool) int32 {
	if c.fn.setBias == 0 {
		return rcUnsupported
	}
	return rc(native.Call(c.fn.setBias, uintptr(h), b2u(on)))
}

// cleanText bounds a library string and strips control characters.
func cleanText(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if b.Len() >= maxText {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// LibSpec describes the native library of this driver (its file names per operating system), for the diagnostics.
func LibSpec() native.Spec { return libSpec }
