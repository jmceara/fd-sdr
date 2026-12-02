package fft

import (
	"math/bits"

	"git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"
)

// The split plan: the same Stockham autosort transform, arranged for a small
// core where a pass costs more in loads and stores than in arithmetic.
//
//   - Between the first and the last pass the vector is in the split layout of
//     package simd (four real parts, then four imaginary parts), so the passes
//     load and store whole registers.
//   - After the first radix-4 pass the passes are radix-8, with one or two
//     radix-4 passes before them when the remaining log2 is not a multiple of
//     3: N = 16384 takes 5 sweeps of the vector instead of 7.
//   - The last pass has unit twiddles and multiplies nothing.
//   - The passes alternate between two buffers of the plan, never dst: the
//     eight parts a radix-8 pass reads are a power of two apart, which puts
//     eight streams in the same sets of a small 2-way L1 cache, so the pass
//     before it writes them with a gap of one cache line between parts. dst
//     could not hold the gaps.
//
// Measured and left out: zeroing the destination lines with DC ZVA before a
// pass writes them (slower on a Cortex-A72, cold caches included), running a
// pass in cache-sized pieces, software prefetch of the eight input streams.

const (
	// splitMin is the smallest size of the split plan: below it a pass has
	// strides that are not whole registers.
	splitMin = 16
	// splitMax is the largest size of the split plan. It works on four
	// vectors (src, dst and two buffers) where the interleaved plan has
	// three; beyond 16384 they no longer fit in a 1 MiB second-level cache and
	// the interleaved plan is as fast (32768) or faster (65536) on a
	// Cortex-A72.
	splitMax = 16384
	// splitBig is the size from which the eight parts of a radix-8 pass input
	// are a page or more apart, and so are padded.
	splitBig = 4096
)

// splitPad is the gap, in values, between the eight parts of a radix-8 pass
// input: one 64-byte line.
func splitPad(n int) int {
	if n >= splitBig {
		return 8
	}
	return 0
}

// buildSplitStages plans the passes of a size-n transform (n ≥ splitMin): a
// radix-4 first pass with its twiddles in the split layout, then radix-4
// passes until the remaining length is a power of 8, then radix-8 passes.
func buildSplitStages(n int, sign float64) []stage {
	m := n / 4
	tw := make([]complex64, 3*m)
	for p := range m {
		for k := 1; k < 4; k++ {
			simd.SetSplit(tw, 12*(p>>2)+4*(k-1)+p&3, twiddle(k*p, n, sign))
		}
	}
	st := []stage{{n: n, s: 1, radix: 4, tw: tw}}
	s := 4
	for l := m; l > 1; {
		r := 4
		if bits.TrailingZeros(uint(l))%3 == 0 {
			r = 8
		}
		tw := make([]complex64, (r-1)*(l/r))
		for p := range l / r {
			for k := 1; k < r; k++ {
				tw[(r-1)*p+k-1] = twiddle(k*p, l, sign)
			}
		}
		st = append(st, stage{n: l, s: s, radix: r, tw: tw})
		l, s = l/r, s*r
	}
	return st
}

// runSplit runs the passes src → a → b → a → … → dst. A buffer that a radix-8
// pass reads holds eight parts n/8+pad apart; with a gap between them its
// writer fills it part by part: eight calls of the kernel, each on an eighth
// of the groups.
func (p *Plan) runSplit(st []stage, dst, src []complex64, inv bool) {
	n, k := p.n, len(st)
	l := n / 4
	x, xstep := src, 0
	for j := range st[:k-1] {
		s := &st[j]
		y := p.a
		if j&1 == 1 {
			y = p.b
		}
		ystep, calls := 0, 1
		if st[j+1].radix == 8 {
			ystep = n/8 + p.t.pad
			if p.t.pad > 0 {
				calls = 8
			}
		}
		per := s.n / s.radix / calls // groups of s.s butterflies in a call (the first pass: butterflies)
		for g := range calls {
			o := y[g*ystep:][:n/calls]
			lo, hi := g*per*s.s, (g+1)*per*s.s
			if s.radix == 8 {
				simd.Radix8PassSplit(o, x[lo:], xstep, s.s, s.tw[7*g*per:7*(g+1)*per], inv)
				continue
			}
			a, b, c, d := x[lo:hi], x[l+lo:l+hi], x[2*l+lo:2*l+hi], x[3*l+lo:3*l+hi]
			if inv {
				b, d = d, b
			}
			tw := s.tw[3*g*per : 3*(g+1)*per]
			if j == 0 {
				simd.Radix4FirstPassSplit(o, a, b, c, d, tw)
			} else {
				simd.Radix4PassSplit(o, a, b, c, d, s.s, tw)
			}
		}
		x, xstep = y, ystep
	}
	if st[k-1].radix == 8 {
		simd.Radix8LastPassSplit(dst, x, xstep, inv)
		return
	}
	a, b, c, d := x[:l], x[l:2*l], x[2*l:3*l], x[3*l:4*l]
	if inv {
		b, d = d, b
	}
	simd.Radix4LastPassSplit(dst, a, b, c, d)
}
