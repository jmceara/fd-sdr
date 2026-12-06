// Interface facts of SpyServer protocol 2.0.1700 (a closed-source server), written from the author's own
// protocol notes in SatWebReceiver (relicensed under Apache-2.0 by its author). No code of any client is copied.

package spyserver

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// ProtocolVersion is sent in HELLO: 2.0.1700.
const ProtocolVersion uint32 = 2<<24 | 0<<16 | 1700

const (
	headerBytes     = 20
	maxBodyBytes    = 1 << 20
	deviceInfoBytes = 48
	clientSyncBytes = 36
)

// Command types (client to server).
const (
	cmdHello      uint32 = 0
	cmdSetSetting uint32 = 2
	cmdPing       uint32 = 3
)

// Settings of SET_SETTING.
const (
	setStreamingMode    uint32 = 0
	setStreamingEnabled uint32 = 1
	setGain             uint32 = 2
	setIQFormat         uint32 = 100
	setIQFrequency      uint32 = 101
	setIQDecimation     uint32 = 102
	streamModeIQOnly    uint32 = 1
)

// Message types (low 16 bits of the header's type field).
const (
	msgDeviceInfo uint16 = 0
	msgClientSync uint16 = 1
	msgPong       uint16 = 2
	msgIQUint8    uint16 = 100
	msgIQInt16    uint16 = 101
	msgIQInt24    uint16 = 102
	msgIQFloat    uint16 = 103
)

// IQ format codes.
const (
	fmtNone  uint32 = 0
	fmtUint8 uint32 = 1
	fmtInt16 uint32 = 2
	fmtInt24 uint32 = 3
	fmtFloat uint32 = 4
)

// ErrProtocol means the peer does not speak the SpyServer protocol, or sent something malformed.
var ErrProtocol = errors.New("spyserver: protocol error")

// DeviceInfo is the receiver a server offers.
type DeviceInfo struct {
	Type             uint32
	Serial           uint32
	MaxSampleRate    uint32
	MaxBandwidth     uint32
	DecimationStages uint32
	GainStages       uint32
	MaxGainIndex     uint32
	MinFrequency     uint32
	MaxFrequency     uint32
	Resolution       uint32
	MinDecimation    uint32
	ForcedFormat     uint32
}

// TypeName names the receiver type.
func (d DeviceInfo) TypeName() string {
	switch d.Type {
	case 1:
		return "Airspy One"
	case 2:
		return "Airspy HF+"
	case 3:
		return "RTL-SDR"
	}
	return fmt.Sprintf("receiver type %d", d.Type)
}

// Rates lists the sample rates the server can stream, highest first.
func (d DeviceInfo) Rates() []int {
	var out []int
	for s := d.MinDecimation; s <= d.DecimationStages; s++ {
		out = append(out, int(d.MaxSampleRate>>s))
	}
	return out
}

// ClientSync is the server's view of this client.
type ClientSync struct {
	CanControl   bool
	Gain         uint32
	DeviceCenter uint32
	IQCenter     uint32
	FFTCenter    uint32
	MinIQCenter  uint32
	MaxIQCenter  uint32
}

type header struct {
	protocol uint32
	kind     uint16
	sequence uint32
	body     uint32
}

func parseHeader(b []byte) (header, error) {
	le := binary.LittleEndian
	h := header{protocol: le.Uint32(b), kind: uint16(le.Uint32(b[4:])), sequence: le.Uint32(b[12:]), body: le.Uint32(b[16:])}
	if h.body > maxBodyBytes {
		return h, fmt.Errorf("%w: body of %d bytes", ErrProtocol, h.body)
	}
	if (h.body > 0 || h.protocol != 0) && h.protocol>>24 != ProtocolVersion>>24 {
		return h, fmt.Errorf("%w: protocol 0x%08x is not version 2", ErrProtocol, h.protocol)
	}
	return h, nil
}

func parseDeviceInfo(b []byte) (DeviceInfo, error) {
	var d DeviceInfo
	if len(b) < deviceInfoBytes {
		return d, fmt.Errorf("%w: short device information", ErrProtocol)
	}
	for i, p := range []*uint32{&d.Type, &d.Serial, &d.MaxSampleRate, &d.MaxBandwidth, &d.DecimationStages,
		&d.GainStages, &d.MaxGainIndex, &d.MinFrequency, &d.MaxFrequency, &d.Resolution, &d.MinDecimation, &d.ForcedFormat} {
		*p = binary.LittleEndian.Uint32(b[4*i:])
	}
	if d.Type == 0 {
		return d, nil // no receiver to offer: the caller reports busy
	}
	if d.MaxSampleRate == 0 || d.MaxSampleRate > 100_000_000 || d.DecimationStages > 24 || d.MinDecimation > d.DecimationStages ||
		d.MaxGainIndex > 1000 || d.MinFrequency >= d.MaxFrequency || d.ForcedFormat > fmtFloat {
		return d, fmt.Errorf("%w: device information out of range", ErrProtocol)
	}
	return d, nil
}

func parseClientSync(b []byte) (ClientSync, error) {
	var s ClientSync
	if len(b) < clientSyncBytes {
		return s, fmt.Errorf("%w: short client sync", ErrProtocol)
	}
	w := func(i int) uint32 { return binary.LittleEndian.Uint32(b[4*i:]) }
	s.CanControl = w(0) != 0
	s.Gain, s.DeviceCenter, s.IQCenter, s.FFTCenter = w(1), w(2), w(3), w(4)
	s.MinIQCenter, s.MaxIQCenter = w(5), w(6)
	return s, nil
}

func command(kind uint32, body []byte) []byte {
	b := make([]byte, 8, 8+len(body))
	binary.LittleEndian.PutUint32(b, kind)
	binary.LittleEndian.PutUint32(b[4:], uint32(len(body)))
	return append(b, body...)
}

func hello(client string) []byte {
	body := binary.LittleEndian.AppendUint32(nil, ProtocolVersion)
	return command(cmdHello, append(body, client...))
}

func setSetting(setting, value uint32) []byte {
	body := binary.LittleEndian.AppendUint32(nil, setting)
	return command(cmdSetSetting, binary.LittleEndian.AppendUint32(body, value))
}
