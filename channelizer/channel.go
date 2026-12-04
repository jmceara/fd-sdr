package channelizer

import (
	"math"
	"sync/atomic"

	"git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"
)

// turn is one turn of a 64-bit phase accumulator, as a float.
const turn = 1 << 64

// maxRotPhases is the largest number of distinct block phases for which a
// bin-aligned channel keeps one pre-rotated copy of its response per phase.
const maxRotPhases = 64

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
	// rotBuf holds one hop's rotation (table times the hop's phasor) and
	// phBuf the phasor repeated, so both multiplies run as vector passes.
	rotBuf, phBuf []complex64
	// wk (pruned bank): e^(−j2π·k_i/N) of each of the M bins k_i, the
	// variable of the radix-16 polynomial Σ_c wk^c·Z_c (combine).
	wk []complex64
	// hRot (bin-aligned channel, inc = 0): the response times each block
	// phasor, hRot[q][i] = h[i]·e^(−j2π·q·rotDiv/N). rot is always a multiple
	// of rotDiv = gcd(N, Hop, Overlap), so the rotation of a hop comes from a
	// small set, and the inverse FFT is linear: rotating the response replaces
	// the two vector passes over the output. nil otherwise.
	hRot   [][]complex64
	rotDiv int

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
func newChannel(cfg Config, spec ChannelSpec, resp *response, sink Sink, split int) *Channel {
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
	if split > 0 {
		m := cfg.ChannelSize
		c.wk = make([]complex64, m)
		for i := range c.wk {
			k := k0 + i
			if i >= m/2 {
				k -= m
			}
			c.wk[i] = twiddle(k, n)
		}
	}
	if g := gcd(n, gcd(cfg.Hop(), cfg.Overlap)); c.inc == 0 && n/g <= maxRotPhases {
		c.rotDiv = g
		c.hRot = make([][]complex64, n/g)
		for q := range c.hRot {
			s, co := math.Sincos(-2 * math.Pi * float64(q*g) / float64(n))
			v := complex(co, s)
			r := make([]complex64, len(resp.bins))
			for i, h := range resp.bins {
				r[i] = complex64(complex128(h) * v)
			}
			c.hRot[q] = r
		}
	}
	out := cfg.Hop() / cfg.Decimation()
	c.table = make([]complex64, out)
	c.rotBuf, c.phBuf = make([]complex64, out), make([]complex64, out)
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
	rotated := c.hRot != nil
	if rotated {
		h = c.hRot[c.rot/c.rotDiv]
	}
	if b.split > 0 {
		combine(buf, b.colZ, b.split, b.colN, b.colStride, c.k0, c.wk, h)
	} else {
		gather(buf[:half], b.bins, c.k0, h[:half])
		gather(buf[half:], b.bins, c.k0-half, h[half:])
	}
	b.inv.Inverse(buf, buf)
	out := buf[m-len(c.table):]
	// One phasor per hop: block re-reference (−rot/N turn) + residual phase,
	// already in h for a bin-aligned channel.
	if ph := c.phase - uint64(c.rot)<<c.rotShift; !rotated && (ph != 0 || c.inc != 0) {
		c.rotate(out, phasor(ph))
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

// combine writes the M bins around k0 times the response h into dst (FFT
// order: k0…k0+M/2−1 then k0−M/2…k0−1) from the column spectra z (cols
// columns of cn bins, column c at z[c·stride:]): X[k] = Σ_c w^c·Z_c[k mod cn]
// with w = wk[i] = e^(−j2π·k/N), by Horner's rule (simd.Horner). It reads each
// column bin once and keeps the sum in registers; a twiddle table per column
// with a multiply-accumulate pass per column (dst read and written cols
// times) cost five times more on a Pi 3.
func combine(dst, z []complex64, cols, cn, stride, k0 int, wk, h []complex64) {
	half := len(dst) / 2
	hornerWrap(dst[:half], z, cols, cn, stride, k0, wk[:half], h[:half])
	hornerWrap(dst[half:], z, cols, cn, stride, k0-half, wk[half:], h[half:])
}

// hornerWrap is combine for consecutive bins from start, split where the
// column index wraps at cn.
func hornerWrap(dst, z []complex64, cols, cn, stride, start int, wk, h []complex64) {
	k := ((start % cn) + cn) % cn
	first := min(len(dst), cn-k)
	simd.Horner(dst[:first], z[k:], stride, cols, wk[:first], h[:first])
	if first < len(dst) {
		simd.Horner(dst[first:], z, stride, cols, wk[first:], h[first:])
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

// rotate multiplies out by the residual-NCO table times the hop's phasor v,
// as two vector multiplies (table·v, then out·that): a scalar pass applying
// v cost several times more on a small ARM core (Go computes a complex64
// product in float64).
func (c *Channel) rotate(out []complex64, v complex64) {
	k := len(out)
	pv := c.phBuf[:k]
	for i := range pv {
		pv[i] = v
	}
	r := c.rotBuf[:k]
	simd.Mul(r, c.table[:k], pv)
	simd.Mul(out, out, r)
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}
