// Package fft is the complex64 FFT of a multichannel receiver: Stockham
// autosort, radix-4 stages with one radix-2 stage when log2(N) is odd,
// precomputed twiddles shared through a process-wide cache, and a real-input
// transform built on the complex one. Complex128 libraries (gonum) double the
// memory traffic; this one stays in complex64 end to end. Double is the other
// one, in complex128 and for sizes that are not a power of two.
//
// Where the split layout passes have vector kernels (arm64, simd.SplitNative)
// sizes 16 to 16384 take another plan (split.go): radix-8 passes and a layout
// that needs no de-interleaving between passes.
//
// A Plan owns its scratch buffers, so one Plan must not be used by two
// goroutines at once; the twiddle tables behind it are immutable and shared.
// Transforms are unnormalised: Inverse(Forward(x)) = N·x.
package fft

import (
	"errors"
	"math"
	"math/bits"
	"sync"

	"github.com/jmceara/fd-sdr/dsp/simd"
)

// ErrSize is returned for a size that is not a power of two ≥ 1.
var ErrSize = errors.New("fft: size must be a power of two")

// ErrDoubleSize is returned by NewDouble for a size with other prime factors.
var ErrDoubleSize = errors.New("fft: size must have no prime factors other than 2, 3 and 5")

// stage is one Stockham pass: n is the length of the sub-transforms it splits,
// s the stride (number of interleaved sub-transforms), radix 4 or 2.
type stage struct {
	n, s, radix int
	tw          []complex64 // radix 4: w1,w2,w3 per p (3·n/4; planar w1[]|w2[]|w3[] when s = 1); radix 2: w per p (n/2)
}

// tables are the immutable per-size twiddles of both directions. split says
// that the stages are those of the split layout plan (split.go), pad is the
// gap that plan leaves between the eight parts of a radix-8 pass input.
type tables struct {
	fwd, inv []stage
	split    bool
	pad      int
}

var cache sync.Map // int → *tables

func twiddle(k, n int, sign float64) complex64 {
	s, c := math.Sincos(sign * 2 * math.Pi * float64(k) / float64(n))
	return complex(float32(c), float32(s))
}

func buildStages(n int, sign float64) []stage {
	var st []stage
	s := 1
	for l := n; l > 1; {
		if l >= 4 {
			m := l / 4
			tw := make([]complex64, 3*m)
			for p := range m {
				w1, w2, w3 := twiddle(p, l, sign), twiddle(2*p, l, sign), twiddle(3*p, l, sign)
				if s == 1 { // first pass: planar (simd.Radix4FirstPass)
					tw[p], tw[m+p], tw[2*m+p] = w1, w2, w3
				} else {
					tw[3*p], tw[3*p+1], tw[3*p+2] = w1, w2, w3
				}
			}
			st = append(st, stage{n: l, s: s, radix: 4, tw: tw})
			l, s = m, s*4
			continue
		}
		st = append(st, stage{n: 2, s: s, radix: 2, tw: []complex64{1}})
		l, s = 1, s*2
	}
	return st
}

func tablesFor(n int) *tables {
	if t, ok := cache.Load(n); ok {
		return t.(*tables)
	}
	v, _ := cache.LoadOrStore(n, buildTables(n, simd.SplitNative() && n >= splitMin && n <= splitMax))
	return v.(*tables)
}

func buildTables(n int, split bool) *tables {
	if split {
		return &tables{fwd: buildSplitStages(n, -1), inv: buildSplitStages(n, +1), split: true, pad: splitPad(n)}
	}
	return &tables{fwd: buildStages(n, -1), inv: buildStages(n, +1)}
}

// Plan transforms complex64 vectors of one size.
type Plan struct {
	n       int
	t       *tables
	scratch []complex64 // interleaved plan: the buffer the passes alternate with dst
	a, b    []complex64 // split plan: the two buffers between the passes
}

// NewPlan returns a plan for size n (a power of two). The twiddles come from
// the shared cache; only the scratch buffers are allocated per plan.
func NewPlan(n int) (*Plan, error) {
	if n < 1 || bits.OnesCount(uint(n)) != 1 {
		return nil, ErrSize
	}
	return newPlan(n, tablesFor(n)), nil
}

func newPlan(n int, t *tables) *Plan {
	p := &Plan{n: n, t: t}
	if !t.split {
		p.scratch = make([]complex64, n)
		return p
	}
	p.a = make([]complex64, n+7*t.pad)
	if len(t.fwd) > 2 {
		p.b = make([]complex64, n+7*t.pad)
	}
	return p
}

// Len returns the transform size.
func (p *Plan) Len() int { return p.n }

// Forward writes X[k] = Σ x[j]·e^(−2πi·jk/N) of src into dst. Both must have
// length ≥ N; dst may be src.
func (p *Plan) Forward(dst, src []complex64) { p.run(p.t.fwd, dst[:p.n], src[:p.n], false) }

// Inverse writes x[j] = Σ X[k]·e^(+2πi·jk/N) (unnormalised) of src into dst.
func (p *Plan) Inverse(dst, src []complex64) { p.run(p.t.inv, dst[:p.n], src[:p.n], true) }

func (p *Plan) run(st []stage, dst, src []complex64, inv bool) {
	if p.t.split {
		p.runSplit(st, dst, src, inv)
		return
	}
	k := len(st)
	if k == 0 {
		dst[0] = src[0]
		return
	}
	// Stage j writes buf[j+1]; buf[k] must be dst. Walking back, buffers
	// alternate dst/scratch; buf[1] is dst when k is odd, so an in-place call
	// with odd k reads its input from a copy in scratch.
	x := src
	if k%2 == 1 && &src[0] == &dst[0] {
		copy(p.scratch, src)
		x = p.scratch
	}
	for j, s := range st {
		var y []complex64
		if (k-j-1)%2 == 0 {
			y = dst
		} else {
			y = p.scratch
		}
		if s.radix == 4 {
			radix4(y, x, s.n, s.s, s.tw, inv)
		} else {
			radix2(y, x, s.s)
		}
		x = y
	}
}
