// Package soapy drives any SoapySDR device (SoapyRTLSDR, SoapyAirspy,
// SoapyRemote, …) through the SoapySDR 0.8 C API loaded at run time without
// cgo. Written from the public C headers
// (SoapySDR/Device.h, Types.h, Constants.h, Errors.h); nothing ported.
package soapy

import (
	"math"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/driver/native"
)

var libSpec = native.Spec{
	Name: "SoapySDR",
	Files: native.Names{
		Linux:   []string{"libSoapySDR.so.0.8", "libSoapySDR.so"},
		Windows: []string{"SoapySDR.dll"},
		Darwin:  []string{"libSoapySDR.0.8.dylib", "libSoapySDR.dylib"},
	},
	Hint: "install SoapySDR 0.8 and a module for the device (Linux: apt install libsoapysdr0.8 soapysdr0.8-module-rtlsdr; Windows: PothosSDR or radioconda)",
}

const (
	dirRX = 1 // SOAPY_SDR_RX

	// readStream results (SoapySDR/Errors.h).
	errTimeout   = -1
	errStream    = -2
	errCorrupt   = -3
	errOverflow  = -4
	errNotSupp   = -5
	errTime      = -6
	errUnderflow = -7

	maxText = 256
)

type handle uintptr

// lib is the seam between the driver and SoapySDR (mocked in tests).
type lib interface {
	enumerate(args string) []map[string]string
	make(args string) (handle, string)
	unmake(h handle)
	sampleRates(h handle) []float64
	freqRange(h handle) (float64, float64)
	gainNames(h handle) []string
	setSampleRate(h handle, rate float64) int32
	setFrequency(h handle, hz float64) int32
	setGainMode(h handle, auto bool) int32
	setGain(h handle, db float64) int32
	setGainElement(h handle, name string, db float64) int32
	setFreqCorrection(h handle, ppm float64) int32
	writeSetting(h handle, key, value string) int32
	// setAntenna selects the named receive antenna (or input) of channel 0.
	setAntenna(h handle, name string) int32
	// readSetting returns the module's value for key; "" = unknown key.
	readSetting(h handle, key string) string
	setupStream(h handle, format string) (uintptr, string)
	activate(h handle, st uintptr) int32
	deactivate(h handle, st uintptr) int32
	closeStream(h handle, st uintptr) int32
	newReader(h handle, st uintptr) reader
	lastError() string
}

// reader calls SoapySDRDevice_readStream without allocating.
type reader interface {
	// read fills buf with up to len(buf)/bps samples; returns samples read
	// (>0) or a negative SoapySDR error.
	read(buf []byte, bps int, timeoutUs int) int32
}

// cLib binds the C API. Functions taking or returning double go through
// purego.RegisterFunc (SyscallN cannot place mixed int/float arguments on
// System V); they are control paths only. readStream uses CallArgs.
type cLib struct {
	enumerate_, kwargsListClear, makeStr, unmake_, lastError_, listRates, freqRangeFn,
	listGains, stringsClear, free, setupStream_, activate_, deactivate_, closeStream_,
	readStream, setGainMode_, writeSetting_, readSetting_, setAntenna_ uintptr

	setSampleRateF    func(dev uintptr, dir int32, ch uint64, rate float64) int32
	setFrequencyF     func(dev uintptr, dir int32, ch uint64, hz float64, args uintptr) int32
	setGainF          func(dev uintptr, dir int32, ch uint64, db float64) int32
	setGainElementF   func(dev uintptr, dir int32, ch uint64, name string, db float64) int32
	setFreqCorrF      func(dev uintptr, dir int32, ch uint64, ppm float64) int32
	hasFreqCorrection bool
}

var (
	loadMu sync.Mutex
	loaded *cLib
)

// loadLib loads SoapySDR once per process and checks the API is 0.8.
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
	var apiVersion, setRate, setFreq, setGain, setGainEl, setCorr uintptr
	if err := l.Bind([]native.Sym{
		{Name: "SoapySDR_getAPIVersion", Fn: &apiVersion},
		{Name: "SoapySDRDevice_enumerateStrArgs", Fn: &c.enumerate_},
		{Name: "SoapySDRKwargsList_clear", Fn: &c.kwargsListClear},
		{Name: "SoapySDRDevice_makeStrArgs", Fn: &c.makeStr},
		{Name: "SoapySDRDevice_unmake", Fn: &c.unmake_},
		{Name: "SoapySDRDevice_lastError", Fn: &c.lastError_},
		{Name: "SoapySDRDevice_listSampleRates", Fn: &c.listRates},
		{Name: "SoapySDRDevice_getFrequencyRange", Fn: &c.freqRangeFn},
		{Name: "SoapySDRDevice_listGains", Fn: &c.listGains},
		{Name: "SoapySDRStrings_clear", Fn: &c.stringsClear},
		{Name: "SoapySDR_free", Fn: &c.free},
		{Name: "SoapySDRDevice_setupStream", Fn: &c.setupStream_},
		{Name: "SoapySDRDevice_activateStream", Fn: &c.activate_},
		{Name: "SoapySDRDevice_deactivateStream", Fn: &c.deactivate_},
		{Name: "SoapySDRDevice_closeStream", Fn: &c.closeStream_},
		{Name: "SoapySDRDevice_readStream", Fn: &c.readStream},
		{Name: "SoapySDRDevice_setGainMode", Fn: &c.setGainMode_},
		{Name: "SoapySDRDevice_writeSetting", Fn: &c.writeSetting_},
		{Name: "SoapySDRDevice_readSetting", Fn: &c.readSetting_},
		{Name: "SoapySDRDevice_setAntenna", Fn: &c.setAntenna_},
		{Name: "SoapySDRDevice_setSampleRate", Fn: &setRate},
		{Name: "SoapySDRDevice_setFrequency", Fn: &setFreq},
		{Name: "SoapySDRDevice_setGain", Fn: &setGain},
		{Name: "SoapySDRDevice_setGainElement", Fn: &setGainEl},
		{Name: "SoapySDRDevice_setFrequencyCorrection", Fn: &setCorr, Optional: true},
	}); err != nil {
		return nil, err
	}
	if v := native.GoString(native.Call(apiVersion), 32); !strings.HasPrefix(v, "0.8") {
		return nil, driver.Unavailable("SoapySDR at " + l.Path + " has API " + v + "; 0.8 is required")
	}
	purego.RegisterFunc(&c.setSampleRateF, setRate)
	purego.RegisterFunc(&c.setFrequencyF, setFreq)
	purego.RegisterFunc(&c.setGainF, setGain)
	purego.RegisterFunc(&c.setGainElementF, setGainEl)
	if setCorr != 0 {
		purego.RegisterFunc(&c.setFreqCorrF, setCorr)
		c.hasFreqCorrection = true
	}
	loaded = c
	return c, nil
}

func rc(r uintptr) int32 { return int32(r) }

func (c *cLib) lastError() string { return native.GoString(native.Call(c.lastError_), maxText) }

// kwargs is SoapySDRKwargs on 64-bit: size_t size; char **keys; char **vals.
type kwargs struct {
	size       uintptr
	keys, vals uintptr
}

func (c *cLib) enumerate(args string) []map[string]string {
	n := native.Out(new(uintptr))
	s := native.CString(args)
	list := native.Call(c.enumerate_, uintptr(unsafe.Pointer(&s[0])), uintptr(unsafe.Pointer(n)))
	if list == 0 {
		return nil
	}
	defer native.Call(c.kwargsListClear, list, *n)
	out := make([]map[string]string, 0, *n)
	for i := uintptr(0); i < *n; i++ {
		kw := (*kwargs)(native.Ptr(list + i*unsafe.Sizeof(kwargs{})))
		m := make(map[string]string, kw.size)
		for j := uintptr(0); j < kw.size; j++ {
			k := *(*uintptr)(native.Ptr(kw.keys + j*8))
			v := *(*uintptr)(native.Ptr(kw.vals + j*8))
			m[native.GoString(k, maxText)] = native.GoString(v, maxText)
		}
		out = append(out, m)
	}
	return out
}

func (c *cLib) make(args string) (handle, string) {
	s := native.CString(args)
	h := native.Call(c.makeStr, uintptr(unsafe.Pointer(&s[0])))
	if h == 0 {
		return 0, c.lastError()
	}
	return handle(h), ""
}

func (c *cLib) unmake(h handle) { native.Call(c.unmake_, uintptr(h)) }

func (c *cLib) sampleRates(h handle) []float64 {
	n := native.Out(new(uintptr))
	p := native.Call(c.listRates, uintptr(h), dirRX, 0, uintptr(unsafe.Pointer(n)))
	if p == 0 {
		return nil
	}
	defer native.Call(c.free, p)
	out := make([]float64, *n)
	copy(out, unsafe.Slice((*float64)(native.Ptr(p)), *n))
	return out
}

func (c *cLib) freqRange(h handle) (float64, float64) {
	n := native.Out(new(uintptr))
	p := native.Call(c.freqRangeFn, uintptr(h), dirRX, 0, uintptr(unsafe.Pointer(n)))
	if p == 0 || *n == 0 {
		return 0, 0
	}
	defer native.Call(c.free, p)
	r := unsafe.Slice((*[3]float64)(native.Ptr(p)), *n) // SoapySDRRange{min, max, step}
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, x := range r {
		lo, hi = math.Min(lo, x[0]), math.Max(hi, x[1])
	}
	return lo, hi
}

func (c *cLib) gainNames(h handle) []string {
	n := native.Out(new(uintptr))
	p := native.Call(c.listGains, uintptr(h), dirRX, 0, uintptr(unsafe.Pointer(n)))
	if p == 0 {
		return nil
	}
	out := make([]string, 0, *n)
	for i := uintptr(0); i < *n; i++ {
		out = append(out, native.GoString(*(*uintptr)(native.Ptr(p + i*8)), maxText))
	}
	holder := native.Out(new(uintptr)) // SoapySDRStrings_clear takes char *** and NULLs it
	*holder = p
	native.Call(c.stringsClear, uintptr(unsafe.Pointer(holder)), *n)
	return out
}

func (c *cLib) setSampleRate(h handle, r float64) int32 {
	return c.setSampleRateF(uintptr(h), dirRX, 0, r)
}
func (c *cLib) setFrequency(h handle, hz float64) int32 {
	return c.setFrequencyF(uintptr(h), dirRX, 0, hz, 0)
}
func (c *cLib) setGainMode(h handle, auto bool) int32 {
	a := uintptr(0)
	if auto {
		a = 1
	}
	return rc(native.Call(c.setGainMode_, uintptr(h), dirRX, 0, a))
}
func (c *cLib) setGain(h handle, db float64) int32 { return c.setGainF(uintptr(h), dirRX, 0, db) }
func (c *cLib) setGainElement(h handle, name string, db float64) int32 {
	return c.setGainElementF(uintptr(h), dirRX, 0, name, db)
}
func (c *cLib) setFreqCorrection(h handle, ppm float64) int32 {
	if !c.hasFreqCorrection {
		return errNotSupp
	}
	return c.setFreqCorrF(uintptr(h), dirRX, 0, ppm)
}
func (c *cLib) writeSetting(h handle, k, v string) int32 {
	ks, vs := native.CString(k), native.CString(v)
	return rc(native.Call(c.writeSetting_, uintptr(h), uintptr(unsafe.Pointer(&ks[0])), uintptr(unsafe.Pointer(&vs[0]))))
}

func (c *cLib) setAntenna(h handle, name string) int32 {
	s := native.CString(name)
	return rc(native.Call(c.setAntenna_, uintptr(h), dirRX, 0, uintptr(unsafe.Pointer(&s[0]))))
}

func (c *cLib) readSetting(h handle, k string) string {
	ks := native.CString(k)
	p := native.Call(c.readSetting_, uintptr(h), uintptr(unsafe.Pointer(&ks[0])))
	runtime.KeepAlive(ks)
	if p == 0 {
		return ""
	}
	defer native.Call(c.free, p) // malloc'd copy (SoapySDR_free)
	return native.GoString(p, maxText)
}

func (c *cLib) setupStream(h handle, format string) (uintptr, string) {
	f := native.CString(format)
	st := native.Call(c.setupStream_, uintptr(h), dirRX, uintptr(unsafe.Pointer(&f[0])), 0, 0, 0)
	if st == 0 {
		return 0, c.lastError()
	}
	return st, ""
}

func (c *cLib) activate(h handle, st uintptr) int32 {
	return rc(native.Call(c.activate_, uintptr(h), st, 0, 0, 0))
}
func (c *cLib) deactivate(h handle, st uintptr) int32 {
	return rc(native.Call(c.deactivate_, uintptr(h), st, 0, 0))
}
func (c *cLib) closeStream(h handle, st uintptr) int32 {
	return rc(native.Call(c.closeStream_, uintptr(h), st))
}

// cReader keeps readStream's arguments and out-parameters on the heap.
type cReader struct {
	fn     uintptr
	args   []uintptr
	buffs  [1]uintptr // void *const *buffs (one channel)
	flags  int32
	timeNs int64
}

func (c *cLib) newReader(h handle, st uintptr) reader {
	r := &cReader{fn: c.readStream, args: make([]uintptr, 7)}
	r.args[0], r.args[1] = uintptr(h), st
	r.args[2] = uintptr(unsafe.Pointer(&r.buffs[0]))
	r.args[4] = uintptr(unsafe.Pointer(&r.flags))
	r.args[5] = uintptr(unsafe.Pointer(&r.timeNs))
	return r
}

func (r *cReader) read(buf []byte, bps, timeoutUs int) int32 {
	r.buffs[0] = uintptr(unsafe.Pointer(&buf[0]))
	r.args[3] = uintptr(len(buf) / bps)
	r.args[6] = uintptr(timeoutUs)
	return rc(native.CallArgs(r.fn, r.args))
}

// LibSpec describes the native library of this driver (its file names per operating system), for the diagnostics.
func LibSpec() native.Spec { return libSpec }
