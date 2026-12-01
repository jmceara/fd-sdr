// Ported from SatWebReceiver crates/swr-dsp/src/freq/mod.rs (relicensed under Apache-2.0 by its author).

package dsp

import "math"

// ncoChunk is the number of samples rotated from one exact phasor.
const ncoChunk = 256

// turn is one turn of the 64-bit phase accumulator, as a float.
const turn = 18446744073709551616.0 // 2^64

// NCO shifts a complex signal by a fixed frequency, phase-continuous across
// calls: y[n] = x[n]·e^(j·2π·shift·n/fs). The phase accumulator is 64-bit fixed
// point (one turn = 2^64): additions wrap exactly, so the phase never drifts and
// the resolution is fs/2^64. Every ncoChunk samples the exact phasor of the
// accumulator is computed in float64 and each sample of the chunk is rotated by
// it times a precomputed table e^(j·2π·k·Δ), so rounding cannot accumulate.
type NCO struct {
	sampleRate float64
	shiftHz    float64
	phase      uint64
	increment  uint64
	table      [ncoChunk]complex64
}

func phasor(phase uint64) complex64 {
	a := float64(phase) / turn * 2 * math.Pi
	s, c := math.Sincos(a)
	return complex(float32(c), float32(s))
}

// NewNCO returns an NCO shifting by shiftHz at sampleRate samples/s; |shiftHz|
// must not exceed sampleRate/2.
func NewNCO(sampleRate, shiftHz float64) (*NCO, error) {
	if !(sampleRate > 0) || math.IsInf(sampleRate, 0) {
		return nil, ErrInvalidParameter
	}
	n := &NCO{sampleRate: sampleRate}
	if err := n.SetShift(shiftHz); err != nil {
		return nil, err
	}
	return n, nil
}

// increment64 converts a shift in Hz into the per-sample phase increment.
func increment64(shiftHz, sampleRate float64) uint64 {
	turns := shiftHz / sampleRate
	turns -= math.Floor(turns) // [0, 1)
	v := math.Round(turns * turn)
	if v >= turn {
		return 0
	}
	// Split to avoid float64→uint64 conversion of values ≥ 2^63.
	if v >= turn/2 {
		return uint64(v-turn/2) + 1<<63
	}
	return uint64(v)
}

// SetShift changes the shift keeping the phase (continuous output). It
// allocates nothing.
func (n *NCO) SetShift(shiftHz float64) error {
	if math.IsNaN(shiftHz) || math.IsInf(shiftHz, 0) || math.Abs(shiftHz) > n.sampleRate/2 {
		return ErrInvalidParameter
	}
	n.shiftHz = shiftHz
	n.increment = increment64(shiftHz, n.sampleRate)
	var k uint64
	for i := range n.table {
		n.table[i] = phasor(k)
		k += n.increment
	}
	return nil
}

// Shift returns the requested shift in Hz.
func (n *NCO) Shift() float64 { return n.shiftHz }

// AppliedShift returns the shift after quantisation to fs/2^64.
func (n *NCO) AppliedShift() float64 {
	t := float64(n.increment) / turn
	if t >= 0.5 {
		t--
	}
	return t * n.sampleRate
}

// Phase returns the accumulator (one turn = 2^64) of the next sample.
func (n *NCO) Phase() uint64 { return n.phase }

// Reset restarts the phase at 0.
func (n *NCO) Reset() { n.phase = 0 }

// Process shifts src into dst (dst may alias src) and returns
// min(len(dst), len(src)).
func (n *NCO) Process(dst, src []complex64) int {
	cnt := min(len(dst), len(src))
	if n.increment == 0 {
		copy(dst[:cnt], src[:cnt])
		return cnt
	}
	for off := 0; off < cnt; off += ncoChunk {
		end := min(off+ncoChunk, cnt)
		base := phasor(n.phase)
		s := src[off:end]
		d := dst[off:end]
		t := n.table[:len(s)]
		for i, x := range s {
			d[i] = x * (base * t[i])
		}
		n.phase += uint64(len(s)) * n.increment
	}
	return cnt
}
