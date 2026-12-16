package sdrpp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// Wire facts of the SDR++ server interface (written from a restatement of its interface, no SDR++ code):
// little-endian; an 8-byte packet header (type u32, size u32 counting the header); command packets add a
// 4-byte command number.
const (
	headerBytes  = 8
	commandBytes = 4
	sampleHeader = 8
	// maxPacket bounds what the client accepts: the server checks nothing itself.
	maxPacket = 64 << 20
)

// Packet types.
const (
	pktCommand            uint32 = 0
	pktCommandAck         uint32 = 1
	pktBaseband           uint32 = 2
	pktBasebandCompressed uint32 = 3
	pktError              uint32 = 6
)

// Commands.
const (
	cmdStart         uint32 = 0x02
	cmdSetFrequency  uint32 = 0x04
	cmdSetSampleType uint32 = 0x06
	cmdSetCompress   uint32 = 0x07
	cmdSetSampleRate uint32 = 0x80 // server → client
	cmdDisconnect    uint32 = 0x81 // server → client
)

// pcmType is the wire sample type of the server.
type pcmType uint16

const (
	pcmInt8    pcmType = 0
	pcmInt16   pcmType = 1
	pcmFloat32 pcmType = 2
)

func (t pcmType) bytes() int {
	switch t {
	case pcmInt8:
		return 2
	case pcmInt16:
		return 4
	case pcmFloat32:
		return 8
	}
	return 0
}

// Samples chooses what the server sends: the zero value is 16-bit integers.
type Samples uint8

// Sample choices.
const (
	Samples16    Samples = iota // 16-bit integers scaled per block (4 bytes per sample)
	Samples8                    // 8-bit integers: half the traffic, 48 dB of range
	SamplesFloat                // 32-bit floats: twice the traffic, no scaling
)

func (s Samples) wire() (pcmType, bool) {
	switch s {
	case Samples16:
		return pcmInt16, true
	case Samples8:
		return pcmInt8, true
	case SamplesFloat:
		return pcmFloat32, true
	}
	return 0, false
}

// ErrProtocol means the peer does not speak the SDR++ server interface, or sent something malformed.
var ErrProtocol = errors.New("sdrpp: protocol error")

type header struct {
	kind uint32
	body int // bytes after the 8-byte header
}

func parseHeader(b []byte) (header, error) {
	size := binary.LittleEndian.Uint32(b[4:8])
	if size < headerBytes || size > maxPacket {
		return header{}, fmt.Errorf("%w: packet of %d bytes", ErrProtocol, size)
	}
	return header{kind: binary.LittleEndian.Uint32(b[0:4]), body: int(size) - headerBytes}, nil
}

// command encodes one command packet with its argument.
func command(cmd uint32, arg []byte) []byte {
	b := make([]byte, headerBytes+commandBytes+len(arg))
	binary.LittleEndian.PutUint32(b[0:4], pktCommand)
	binary.LittleEndian.PutUint32(b[4:8], uint32(len(b)))
	binary.LittleEndian.PutUint32(b[8:12], cmd)
	copy(b[12:], arg)
	return b
}

func f64(v float64) []byte {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], math.Float64bits(v))
	return b[:]
}

// samples describes the baseband payload after its sample header.
type samples struct {
	kind  pcmType
	scale float32
	data  []byte
	n     int // complex samples
}

func parseSamples(body []byte) (samples, error) {
	if len(body) < sampleHeader {
		return samples{}, fmt.Errorf("%w: short baseband packet", ErrProtocol)
	}
	s := samples{kind: pcmType(binary.LittleEndian.Uint16(body[2:4])),
		scale: math.Float32frombits(binary.LittleEndian.Uint32(body[4:8])), data: body[sampleHeader:]}
	bp := s.kind.bytes()
	if bp == 0 || len(s.data)%bp != 0 {
		return samples{}, fmt.Errorf("%w: sample type %d with %d bytes", ErrProtocol, s.kind, len(s.data))
	}
	s.n = len(s.data) / bp
	return s, nil
}

// toCF32 writes samples i0..i0+n of s into out as little-endian float32 I,Q (the scale changes every block,
// so integer samples are not handed on as such).
func (s samples) toCF32(out []byte, i0, n int) {
	switch s.kind {
	case pcmInt16:
		k := s.scale / 32768
		for i := 0; i < 2*n; i++ {
			v := int16(binary.LittleEndian.Uint16(s.data[2*(2*i0+i):]))
			binary.LittleEndian.PutUint32(out[4*i:], math.Float32bits(float32(v)*k))
		}
	case pcmInt8:
		k := s.scale / 128
		for i := 0; i < 2*n; i++ {
			v := int8(s.data[2*i0+i])
			binary.LittleEndian.PutUint32(out[4*i:], math.Float32bits(float32(v)*k))
		}
	default:
		copy(out[:8*n], s.data[8*i0:8*(i0+n)])
	}
}
