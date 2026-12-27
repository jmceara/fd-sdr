// Package rx holds processing that a program puts on the receive path of any device, local or remote, between the
// driver and whatever consumes the samples.
//
// The Corrector removes the DC offset (the spike at the centre of a spectrum that direct-conversion receivers
// show) and, on request, compensates the I/Q imbalance:
//
//	cor := rx.NewCorrector(rx.DCOnly)
//	for b := range blocks {
//		b = cor.Process(b) // on the consumer's goroutine; releases the block it replaces
//		use(b)
//		b.Release()
//	}
//
// The offset is a constant, so this is all software can do about it. Noise of the local oscillator around the
// centre frequency stays; only tuning away from the wanted signal avoids that.
package rx

import (
	"encoding/binary"
	"math"
	"strconv"
	"sync/atomic"

	"github.com/jmceara/fd-sdr/driver"
	"github.com/jmceara/fd-sdr/dsp"
)

// Mode selects what a Corrector removes.
type Mode uint32

// The modes of a Corrector.
const (
	Off     Mode = iota // blocks pass through unchanged, in the device's format
	DCOnly              // the DC offset
	DCAndIQ             // the DC offset and the gain and phase mismatch of I and Q
)

// Time constants of the estimates, in seconds.
const (
	dcTau = 0.05
	iqTau = 1.0
)

// Corrector corrects the blocks of one stream. SetMode may be called from any goroutine; Process from one at a
// time.
type Corrector struct {
	mode atomic.Uint32

	iq     *dsp.IQCorrector
	rate   int
	center int64
	buf    []complex64
	pool   *driver.Pool
	size   int // bytes of the pool's blocks
}

// NewCorrector returns a corrector in the given mode.
func NewCorrector(m Mode) *Corrector {
	c := &Corrector{}
	c.SetMode(m)
	return c
}

// SetMode changes what is removed, from the next block on. Changing between Off and another mode changes the
// format of the blocks Process returns, which a consumer reads from Block.Format.
func (c *Corrector) SetMode(m Mode) { c.mode.Store(uint32(m)) }

// Mode returns the current mode.
func (c *Corrector) Mode() Mode { return Mode(c.mode.Load()) }

// Process returns the corrected form of b, a block in driver.FormatCF32, and releases b. In mode Off, or for a
// block it cannot read (unknown format, no rate, empty), it returns b itself. The caller releases what it gets.
func (c *Corrector) Process(b *driver.Block) *driver.Block {
	m := c.Mode()
	if m == Off {
		c.iq = nil // the offset is re-read when correction comes back
		return b
	}
	n := b.Len()
	if n == 0 || b.Rate <= 0 {
		return b
	}
	if c.iq == nil || c.rate != b.Rate {
		iq, err := dsp.NewIQCorrector(float64(b.Rate), dcTau, iqTau)
		if err != nil {
			return b // a rate too low for the time constants
		}
		c.iq, c.rate, c.center = iq, b.Rate, b.Center
	} else if b.Retuned || b.Center != c.center {
		c.iq.RetuneDC()
		c.center = b.Center
	}
	if cap(c.buf) < n {
		c.buf = make([]complex64, n)
	}
	buf := c.buf[:n]
	if dsp.Convert(buf, b.Format, b.Samples) != n {
		return b
	}
	c.iq.SetBalance(m == DCAndIQ)
	c.iq.Process(buf, buf)

	size := n * driver.FormatCF32.BytesPerSample()
	if c.pool == nil || c.size < size {
		c.pool, c.size = driver.NewPool(size), size
	}
	out := c.pool.Get()
	out.Format = driver.FormatCF32
	out.Samples = out.Samples[:size]
	for i, x := range buf {
		binary.LittleEndian.PutUint32(out.Samples[8*i:], math.Float32bits(real(x)))
		binary.LittleEndian.PutUint32(out.Samples[8*i+4:], math.Float32bits(imag(x)))
	}
	out.Seq, out.CaptureNs, out.Center, out.Rate, out.Retuned = b.Seq, b.CaptureNs, b.Center, b.Rate, b.Retuned
	b.Release()
	return out
}

// SettingDCRemoval is the key of the control of a Corrector.
const SettingDCRemoval = "dc_removal"

var modeValues = [...]string{Off: "off", DCOnly: "dc", DCAndIQ: "dc_iq"}

// Setting describes the corrector the way a device describes its own controls, for a screen built from them.
func (c *Corrector) Setting() driver.SettingInfo {
	return driver.SettingInfo{Key: SettingDCRemoval, Name: "DC removal", Value: modeValues[c.Mode()],
		Options: []driver.SettingOption{{Value: "off", Name: "Off"}, {Value: "dc", Name: "DC offset"},
			{Value: "dc_iq", Name: "DC offset and IQ balance"}}}
}

// Set takes a value of Setting's options.
func (c *Corrector) Set(value string) error {
	for m, v := range modeValues {
		if v == value {
			c.SetMode(Mode(m))
			return nil
		}
	}
	return driver.Unavailable("no DC removal mode called " + strconv.Quote(value))
}

type sink struct {
	next driver.Sink
	c    *Corrector
}

func (s sink) Push(b *driver.Block) { s.next.Push(s.c.Process(b)) }

// Sink returns a sink that corrects every block and hands it to next. The correction then runs on the driver's
// goroutine; a consumer with its own goroutine calls Process there instead, which costs the driver nothing.
func Sink(next driver.Sink, c *Corrector) driver.Sink { return sink{next, c} }
