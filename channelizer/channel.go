package channelizer

import (
	"math"
	"sync/atomic"

	"git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"
)

// turn is one turn of a 64-bit phase accumulator, as a float.
const turn = 1 << 64

// Sink receives the baseband samples of one channel after each hop. The slice
// belongs to the bank and is valid only during the call; Sink runs on the
// goroutine that called Bank.Process and must not block.
type Sink func(c *Channel, baseband []complex64)

// Channel is one channel of a Bank. Its methods are safe from any goroutine;
// its processing state is touched only by Bank.Process.
type Channel struct {
	spec ChannelSpec
	resp *response
	sink Sink
	// k0 is the bin nearest the channel centre (may be negative).
	k0 int
	// residualHz is OffsetHz − k0·BinHz, removed at the channel rate.
	residualHz float64

	// Block phase: the M bins around k0 come out mixed by e^(−j2π·k0·n/N) with
	// n local to the FFT block; rot (mod N) re-references block b to the global
	// sample index, rot_b = k0·(b·Hop − Overlap) mod N.
	rot, rotStep, rotShift int
	// Residual NCO at the channel rate: 64-bit phase (one turn = 2^64),
	// increment per output sample, and e^(j·i·inc) for one hop of outputs.
	phase, inc uint64
	table      []complex64

	removed atomic.Bool
}

// Spec returns the channel specification with defaults filled in.
func (c *Channel) Spec() ChannelSpec { return c.spec }

// Taps returns the channel low-pass at the input rate (shared, read-only).
func (c *Channel) Taps() []float32 { return c.resp.taps }

// Bin returns the FFT bin nearest the channel centre (negative below the
// tuner centre).
func (c *Channel) Bin() int { return c.k0 }

// ResidualHz returns the offset between the channel centre and the centre of
// its bin; the residual NCO removes it.
func (c *Channel) ResidualHz() float64 { return c.residualHz }

// GroupDelay returns the delay of the channel filter in input samples.
func (c *Channel) GroupDelay() float64 { return float64(len(c.resp.taps)-1) / 2 }

func phasor(p uint64) complex64 {
	s, co := math.Sincos(float64(p) / turn * 2 * math.Pi)
	return complex(float32(co), float32(s))
}

// newChannel builds the per-channel state; it allocates (Add time only).
func newChannel(cfg Config, spec ChannelSpec, resp *response, sink Sink) *Channel {
	n := cfg.FFTSize
	k0 := int(math.Round(spec.OffsetHz / cfg.BinHz()))
	c := &Channel{spec: spec, resp: resp, sink: sink, k0: k0}
	c.residualHz = spec.OffsetHz - float64(k0)*cfg.BinHz()
	k := ((k0 % n) + n) % n
	c.rotStep = k * cfg.Hop() % n
	c.rot = (n - k*cfg.Overlap%n) % n
	c.rotShift = 64 - int(math.Log2(float64(n)))
	// −residual in turns per output sample; |residual| ≤ BinHz/2 keeps it far
	// from ±0.5, so the int64 conversion is exact and wraps correctly.
	c.inc = uint64(int64(math.Round(-c.residualHz / cfg.ChannelRate() * turn)))
	out := cfg.Hop() / cfg.Decimation()
	c.table = make([]complex64, out)
	var p uint64
	for i := range c.table {
		c.table[i] = phasor(p)
		p += c.inc
	}
	return c
}

// reset restarts the block and residual phases (Bank.Reset).
func (c *Channel) reset(cfg Config) {
	n := cfg.FFTSize
	k := ((c.k0 % n) + n) % n
	c.rot = (n - k*cfg.Overlap%n) % n
	c.phase = 0
}

// run extracts this channel from the bins of the current hop: M bins around
// k0 times the response, M-point inverse FFT, keep the last Hop/D samples,
// rotate by the block phase and the residual NCO, hand them to the sink.
func (c *Channel) run(b *Bank) {
	m := b.cfg.ChannelSize
	half := m / 2
	buf := b.chBuf
	h := c.resp.bins
	gather(buf[:half], b.bins, c.k0, h[:half])
	gather(buf[half:], b.bins, c.k0-half, h[half:])
	b.inv.Inverse(buf, buf)
	out := buf[m-len(c.table):]
	// One phasor per hop: block re-reference (−rot/N turn) + residual phase.
	ph := c.phase - uint64(c.rot)<<c.rotShift
	if ph != 0 || c.inc != 0 {
		base := phasor(ph)
		t := c.table[:len(out)]
		for i, x := range out {
			out[i] = x * (base * t[i])
		}
	}
	c.phase += uint64(len(out)) * c.inc
	c.rot += c.rotStep
	if c.rot >= b.cfg.FFTSize {
		c.rot -= b.cfg.FFTSize
	}
	if c.sink != nil {
		c.sink(c, out)
	}
}

// gather writes dst[i] = bins[(start+i) mod N]·h[i], splitting the range where
// it wraps past the last bin.
func gather(dst, bins []complex64, start int, h []complex64) {
	n := len(bins)
	start = ((start % n) + n) % n
	first := min(len(dst), n-start)
	simd.Mul(dst[:first], bins[start:start+first], h[:first])
	if first < len(dst) {
		simd.Mul(dst[first:], bins[:len(dst)-first], h[first:])
	}
}
