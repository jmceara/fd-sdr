package plotkit

import (
	"encoding/binary"
	"math"
	"time"

	"github.com/jmceara/fd-sdr/dsp/spectrum"
)

// The binary spectrum frame the plots read: a 40-byte little-endian header (version, kind, device index
// u16, sequence u32, centre and span in Hz f64, bin count u32, floor and step of the quantised levels and
// noise floor f32) followed by one byte per bin.
const (
	FrameVersion = 1
	FrameKind    = 1
	HeaderLen    = 40

	DefaultWidth = 1024
	MinWidth     = 64
	MaxWidth     = 8192
	DefaultFPS   = 10

	// MaxStride bounds the degradation: a slow client gets at worst every MaxStride-th frame of the rate
	// it asked for.
	MaxStride = 8
)

// Params is what a client asks of the spectrum stream (the query, or the JSON it sends to change it).
type Params struct {
	Width int `json:"width"`
	FPS   int `json:"fps"`
}

// Clamp puts both values within their limits; maxFPS is the fastest the source produces frames.
func (p *Params) Clamp(maxFPS int) {
	if p.Width <= 0 {
		p.Width = DefaultWidth
	}
	p.Width = min(max(p.Width, MinWidth), MaxWidth)
	if p.FPS <= 0 {
		p.FPS = DefaultFPS
	}
	p.FPS = min(max(p.FPS, 1), maxFPS)
}

// Frame is one spectrum: Bins are quantised as dsp/spectrum does (FloorDB, StepDB).
type Frame struct {
	Seq      uint32
	CentreHz float64
	SpanHz   float64
	NoiseDB  float32
	// ShiftDB is added to the default floor of the quantised levels (0 = the default): a very quiet source (an HF
	// receiver's spectrum is far below -120 dBFS per bin) is quantised lower so it does not clamp to the bottom.
	ShiftDB float32
	Bins    []byte // lowest frequency first
}

// AppendFrame appends the binary frame of f for device devIdx with at most width bins. Bins are
// max-pooled down, never interpolated up.
func AppendFrame(dst []byte, f Frame, devIdx uint16, width int) []byte {
	n := len(f.Bins)
	out := n
	if width < n {
		out = width
	}
	var hdr [HeaderLen]byte
	hdr[0], hdr[1] = FrameVersion, FrameKind
	binary.LittleEndian.PutUint16(hdr[2:], devIdx)
	binary.LittleEndian.PutUint32(hdr[4:], f.Seq)
	binary.LittleEndian.PutUint64(hdr[8:], math.Float64bits(f.CentreHz))
	binary.LittleEndian.PutUint64(hdr[16:], math.Float64bits(f.SpanHz))
	binary.LittleEndian.PutUint32(hdr[24:], uint32(out))
	binary.LittleEndian.PutUint32(hdr[28:], math.Float32bits(spectrum.FloorDB+f.ShiftDB))
	binary.LittleEndian.PutUint32(hdr[32:], math.Float32bits(spectrum.StepDB))
	binary.LittleEndian.PutUint32(hdr[36:], math.Float32bits(f.NoiseDB))
	dst = append(dst, hdr[:]...)
	if out == n {
		return append(dst, f.Bins...)
	}
	// Max-pool: output bin j covers input bins [j·n/out, (j+1)·n/out), so a narrow carrier never
	// disappears when the view is narrower.
	for j := range out {
		lo, hi := j*n/out, (j+1)*n/out
		m := f.Bins[lo]
		for _, v := range f.Bins[lo+1 : max(hi, lo+1)] {
			m = max(m, v)
		}
		dst = append(dst, m)
	}
	return dst
}

// Pacer degrades one client's stream by stride: when sending a frame takes more than half the frame
// interval the client is sent every 2nd, 4th … MaxStride-th frame, and the stride halves again after about
// 2 s of fast sends. The zero value sends every frame.
type Pacer struct{ stride, skip, fast int }

// Take reports whether the frame that just arrived is to be sent.
func (p *Pacer) Take() bool {
	if p.skip++; p.skip < p.stride {
		return false
	}
	p.skip = 0
	return true
}

// Sent records how long sending the last frame took, at fps frames asked per second.
func (p *Pacer) Sent(took time.Duration, fps int) {
	interval := time.Second / time.Duration(max(fps, 1))
	stride := max(p.stride, 1)
	switch {
	case took > interval/2:
		stride, p.fast = min(stride*2, MaxStride), 0
	case took < interval/8 && stride > 1:
		if p.fast++; p.fast >= 2*fps/stride {
			stride, p.fast = stride/2, 0
		}
	}
	p.stride = stride
}

// Stride is the current degradation: every Stride-th frame is sent.
func (p *Pacer) Stride() int { return max(p.stride, 1) }

// Reset returns to sending every frame (the client changed what it asks).
func (p *Pacer) Reset() { *p = Pacer{} }
