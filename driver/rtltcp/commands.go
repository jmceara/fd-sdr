// Ported from SatWebReceiver crates/swr-sdr-hal/src/drivers/rtltcp/protocol.rs (relicensed under Apache-2.0 by its author).

package rtltcp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
)

// Wire sizes of the public rtl_tcp protocol: the server opens with a 12-byte
// greeting ("RTL0", tuner type u32 BE, gain count u32 BE) and then streams CU8;
// the client sends 5-byte commands (code u8 + parameter u32 BE).
const (
	GreetingBytes = 12
	CommandBytes  = 5
)

// Command codes.
const (
	CmdFrequency      byte = 0x01
	CmdSampleRate     byte = 0x02
	CmdGainMode       byte = 0x03 // 1 = manual, 0 = auto
	CmdGain           byte = 0x04 // tenths of dB, signed
	CmdFreqCorrection byte = 0x05 // ppm, signed
	CmdTestMode       byte = 0x07
	CmdRTLAGC         byte = 0x08
	CmdDirectSampling byte = 0x09
	CmdOffsetTuning   byte = 0x0a
	CmdGainIndex      byte = 0x0d
	CmdBiasTee        byte = 0x0e
)

// Tuner types reported in the greeting.
const (
	TunerUnknown uint32 = iota
	TunerE4000
	TunerFC0012
	TunerFC0013
	TunerFC2580
	TunerR820T
	TunerR828D
)

// ErrGreeting means the peer is not an rtl_tcp server (bad magic or short greeting).
var ErrGreeting = errors.New("rtltcp: not an rtl_tcp server (no RTL0 greeting)")

// Greeting is the server's first message.
type Greeting struct {
	Tuner     uint32
	GainCount uint32
}

// ParseGreeting decodes the 12-byte greeting.
func ParseGreeting(b []byte) (Greeting, error) {
	if len(b) < GreetingBytes || string(b[:4]) != "RTL0" {
		return Greeting{}, ErrGreeting
	}
	return Greeting{Tuner: binary.BigEndian.Uint32(b[4:8]), GainCount: binary.BigEndian.Uint32(b[8:12])}, nil
}

// Encode returns the 12 greeting bytes (used by test servers).
func (g Greeting) Encode() [GreetingBytes]byte {
	var b [GreetingBytes]byte
	copy(b[:4], "RTL0")
	binary.BigEndian.PutUint32(b[4:8], g.Tuner)
	binary.BigEndian.PutUint32(b[8:12], g.GainCount)
	return b
}

// TunerName describes a tuner code.
func TunerName(code uint32) string {
	switch code {
	case TunerUnknown:
		return "unknown tuner"
	case TunerE4000:
		return "E4000"
	case TunerFC0012:
		return "FC0012"
	case TunerFC0013:
		return "FC0013"
	case TunerFC2580:
		return "FC2580"
	case TunerR820T:
		return "R820T"
	case TunerR828D:
		return "R828D"
	}
	return "tuner type " + strconv.FormatUint(uint64(code), 10)
}

// EncodeCommand builds one 5-byte command; signed parameters travel as their
// two's-complement u32.
func EncodeCommand(code byte, param uint32) [CommandBytes]byte {
	var b [CommandBytes]byte
	b[0] = code
	binary.BigEndian.PutUint32(b[1:], param)
	return b
}

// DecodeCommand splits a 5-byte command (used by test servers).
func DecodeCommand(b []byte) (code byte, param uint32, err error) {
	if len(b) < CommandBytes {
		return 0, 0, fmt.Errorf("rtltcp: short command (%d bytes)", len(b))
	}
	return b[0], binary.BigEndian.Uint32(b[1:5]), nil
}

func boolParam(v bool) uint32 {
	if v {
		return 1
	}
	return 0
}

// Sample-rate ranges librtlsdr accepts on the server side.
const (
	rateLowMin  = 225001
	rateLowMax  = 300000
	rateHighMin = 900001
	rateHighMax = 3200000
	// DefaultRate is the preferred rate.
	DefaultRate = 2048000
)

var commonRates = []int{250000, 1024000, 1536000, 1792000, 1920000, 2048000, 2400000, 2560000, 2880000, 3200000}

func validRate(r int) bool {
	return (r >= rateLowMin && r <= rateLowMax) || (r >= rateHighMin && r <= rateHighMax)
}
