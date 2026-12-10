// Ported from SatWebReceiver crates/swr-sdr-hal/src/drivers/airspy/{library,ffi,model}.rs (relicensed under Apache-2.0 by its author).

// Package airspy drives the Airspy R0/R2 and Airspy Mini through libairspy
// loaded at run time without cgo. Samples arrive on a
// libairspy thread through one purego callback that only copies into pool blocks.
package airspy

import (
	"strings"
	"sync"
	"unsafe"

	"github.com/jmceara/fd-sdr/driver/native"
)

var libSpec = native.Spec{
	Name: "libairspy",
	Files: native.Names{
		Linux:   []string{"libairspy.so.0", "libairspy.so"},
		Windows: []string{"airspy.dll"},
		Darwin:  []string{"libairspy.0.dylib", "libairspy.dylib"},
	},
	Hint: "install libairspy (Linux: apt install libairspy0; Windows: airspy host tools x64\\ into %LOCALAPPDATA%\\FD\\native)",
}

// Return codes (airspy.h).
const (
	rcSuccess          = 0
	rcTrue             = 1
	rcInvalidParam     = -2
	rcNotFound         = -5
	rcBusy             = -6
	rcNoMem            = -11
	rcUnsupported      = -12
	rcLibUSB           = -1000
	rcThread           = -1001
	rcStreamingThread  = -1002
	rcStreamingStopped = -1003
	rcOther            = -9999
)

// Sample types (enum airspy_sample_type).
const (
	sampleFloat32IQ = 0
	sampleInt16IQ   = 2
)

// Model identification from the firmware string (board id 0 for both).
const (
	boardIDAirspy    = 0
	nosPrefix        = "AirSpy NOS"
	miniPrefix       = "AirSpy MINI"
	packingMinRC     = 6 // airspy_set_packing needs firmware v1.0.0-rc6
	maxText          = 128
	transferCtxOff   = 8  // airspy_transfer_t: device*, ctx*, samples*, int count, uint64 dropped, enum type
	transferSamples  = 16 //
	transferCountOff = 24 //
	transferDropOff  = 32 //
	rfBiasGPIOPort   = 1  // GPIO_PORT1: the rf bias switch
	rfBiasGPIOPin    = 13 // GPIO_PIN13
)

type handle uintptr

// lib is the seam between the driver and libairspy (mocked in tests).
type lib interface {
	listDevices() ([]uint64, int32)
	openSN(serial uint64) (handle, int32)
	close(h handle) int32
	sampleRates(h handle) ([]uint32, int32)
	setSampleRate(h handle, rate uint32) int32
	setSampleType(h handle, t int32) int32
	startRx(h handle, id uintptr) int32
	stopRx(h handle) int32
	isStreaming(h handle) bool
	boardID(h handle) (uint8, int32)
	boardName(id uint8) string
	version(h handle) (string, int32)
	setFreq(h handle, hz uint32) int32
	setLNAGain(h handle, v uint8) int32
	setMixerGain(h handle, v uint8) int32
	setVGAGain(h handle, v uint8) int32
	setLNAAGC(h handle, on bool) int32
	setMixerAGC(h handle, on bool) int32
	setLinearityGain(h handle, v uint8) int32
	setSensitivityGain(h handle, v uint8) int32
	setRFBias(h handle, on bool) int32
	rfBias(h handle) (bool, int32)
	setPacking(h handle, on bool) int32
}

type cLib struct {
	fn struct {
		list, openSN, close, getRates, setRate, setType, start, stop, isStreaming, boardID,
		boardName, version, setFreq, lna, mixer, vga, lnaAGC, mixerAGC, linearity,
		sensitivity, rfBias, gpioRead, packing uintptr
	}
}

var (
	loadMu sync.Mutex
	loaded *cLib
)

// loadLib loads libairspy once per process; failures are not cached.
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
		{Name: "airspy_list_devices", Fn: &f.list},
		{Name: "airspy_open_sn", Fn: &f.openSN},
		{Name: "airspy_close", Fn: &f.close},
		{Name: "airspy_get_samplerates", Fn: &f.getRates},
		{Name: "airspy_set_samplerate", Fn: &f.setRate},
		{Name: "airspy_set_sample_type", Fn: &f.setType},
		{Name: "airspy_start_rx", Fn: &f.start},
		{Name: "airspy_stop_rx", Fn: &f.stop},
		{Name: "airspy_is_streaming", Fn: &f.isStreaming},
		{Name: "airspy_board_id_read", Fn: &f.boardID},
		{Name: "airspy_board_id_name", Fn: &f.boardName},
		{Name: "airspy_version_string_read", Fn: &f.version},
		{Name: "airspy_set_freq", Fn: &f.setFreq},
		{Name: "airspy_set_lna_gain", Fn: &f.lna},
		{Name: "airspy_set_mixer_gain", Fn: &f.mixer},
		{Name: "airspy_set_vga_gain", Fn: &f.vga},
		{Name: "airspy_set_lna_agc", Fn: &f.lnaAGC},
		{Name: "airspy_set_mixer_agc", Fn: &f.mixerAGC},
		{Name: "airspy_set_linearity_gain", Fn: &f.linearity},
		{Name: "airspy_set_sensitivity_gain", Fn: &f.sensitivity},
		{Name: "airspy_set_rf_bias", Fn: &f.rfBias},
		{Name: "airspy_gpio_read", Fn: &f.gpioRead, Optional: true},
		{Name: "airspy_set_packing", Fn: &f.packing, Optional: true}, // host tools < 1.0.6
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
	return s[:min(int(got), len(s))], 0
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
	if *n == 0 || *n > 64 {
		return nil, rcOther
	}
	s := make([]uint32, *n)
	r := rc(native.Call(c.fn.getRates, uintptr(h), uintptr(unsafe.Pointer(native.Out(&s[0]))), uintptr(len(s))))
	return s, r
}

func (c *cLib) setSampleRate(h handle, r uint32) int32 {
	return rc(native.Call(c.fn.setRate, uintptr(h), uintptr(r)))
}

func (c *cLib) setSampleType(h handle, t int32) int32 {
	return rc(native.Call(c.fn.setType, uintptr(h), uintptr(t)))
}

func (c *cLib) startRx(h handle, id uintptr) int32 {
	return rc(native.Call(c.fn.start, uintptr(h), transferCallback(), id))
}

func (c *cLib) stopRx(h handle) int32 { return rc(native.Call(c.fn.stop, uintptr(h))) }

func (c *cLib) isStreaming(h handle) bool {
	return rc(native.Call(c.fn.isStreaming, uintptr(h))) == rcTrue
}

func (c *cLib) boardID(h handle) (uint8, int32) {
	v := native.Out(new(uint8))
	r := rc(native.Call(c.fn.boardID, uintptr(h), uintptr(unsafe.Pointer(v))))
	return *v, r
}

func (c *cLib) boardName(id uint8) string {
	return native.GoString(native.Call(c.fn.boardName, uintptr(id)), maxText)
}

func (c *cLib) version(h handle) (string, int32) {
	buf := make([]byte, 255)
	r := rc(native.Call(c.fn.version, uintptr(h), uintptr(unsafe.Pointer(native.Out(&buf[0]))), uintptr(len(buf))))
	return native.CStr(buf), r
}

func (c *cLib) setFreq(h handle, hz uint32) int32 {
	return rc(native.Call(c.fn.setFreq, uintptr(h), uintptr(hz)))
}
func (c *cLib) setLNAGain(h handle, v uint8) int32 {
	return rc(native.Call(c.fn.lna, uintptr(h), uintptr(v)))
}
func (c *cLib) setMixerGain(h handle, v uint8) int32 {
	return rc(native.Call(c.fn.mixer, uintptr(h), uintptr(v)))
}
func (c *cLib) setVGAGain(h handle, v uint8) int32 {
	return rc(native.Call(c.fn.vga, uintptr(h), uintptr(v)))
}
func (c *cLib) setLNAAGC(h handle, on bool) int32 {
	return rc(native.Call(c.fn.lnaAGC, uintptr(h), b2u(on)))
}
func (c *cLib) setMixerAGC(h handle, on bool) int32 {
	return rc(native.Call(c.fn.mixerAGC, uintptr(h), b2u(on)))
}
func (c *cLib) setLinearityGain(h handle, v uint8) int32 {
	return rc(native.Call(c.fn.linearity, uintptr(h), uintptr(v)))
}
func (c *cLib) setSensitivityGain(h handle, v uint8) int32 {
	return rc(native.Call(c.fn.sensitivity, uintptr(h), uintptr(v)))
}
func (c *cLib) setRFBias(h handle, on bool) int32 {
	return rc(native.Call(c.fn.rfBias, uintptr(h), b2u(on)))
}

// rfBias reads the rf bias back from the board: airspy_set_rf_bias drives
// GPIO port 1 pin 13 (airspy.h airspy_gpio_port_t/pin_t), so the pin level is
// the state the board really has, not the last value written.
func (c *cLib) rfBias(h handle) (bool, int32) {
	if c.fn.gpioRead == 0 {
		return false, rcUnsupported
	}
	v := native.Out(new(uint8))
	r := rc(native.Call(c.fn.gpioRead, uintptr(h), rfBiasGPIOPort, rfBiasGPIOPin, uintptr(unsafe.Pointer(v))))
	return *v != 0, r
}

func (c *cLib) setPacking(h handle, on bool) int32 {
	if c.fn.packing == 0 {
		return rcUnsupported
	}
	return rc(native.Call(c.fn.packing, uintptr(h), b2u(on)))
}

// model identifies the unit from its board id and firmware string.
func model(boardID uint8, firmware string) string {
	if boardID == boardIDAirspy {
		switch {
		case strings.HasPrefix(firmware, nosPrefix):
			return "Airspy R0/R2"
		case strings.HasPrefix(firmware, miniPrefix):
			return "Airspy Mini"
		}
	}
	return ""
}

// firmwareRC returns N of "v1.0.0-rcN" in the firmware string, or -1.
func firmwareRC(firmware string) int {
	i := strings.Index(firmware, "v1.0.0-rc")
	if i < 0 {
		return -1
	}
	n, digits := 0, 0
	for _, c := range firmware[i+len("v1.0.0-rc"):] {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
		digits++
	}
	if digits == 0 {
		return -1
	}
	return n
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
