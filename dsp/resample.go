// Ported from SatWebReceiver crates/swr-dsp/src/resample/mod.rs (relicensed under Apache-2.0 by its author).

package dsp

import "math"

// ArbitraryBranches is the number of polyphase branches of the arbitrary-ratio resampler.
const ArbitraryBranches = 64

// MaxRationalFactor bounds L and M of the rational resampler after reduction.
const MaxRationalFactor = 1024

const (
	fracBits   = 40
	fracOne    = int64(1) << fracBits
	branchBits = 6 // log2(ArbitraryBranches)
	muBits     = fracBits - branchBits
)

// ResamplerSpec is the anti-alias / anti-image design shared by the resamplers.
type ResamplerSpec struct {
	AttenuationDB float64 // 21..150
	// PassbandFraction is the passband edge as a fraction of the Nyquist
	// frequency of the lower of the two rates, in (0, 1). The stopband starts at
	// that Nyquist frequency.
	PassbandFraction float64
}

// DefaultResamplerSpec is 60 dB with the passband at 80 % of the lower Nyquist.
var DefaultResamplerSpec = ResamplerSpec{AttenuationDB: 60, PassbandFraction: 0.8}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// polyphaseBank designs a prototype at `branches` times the input rate and
// splits it into `branches` reversed branches of equal width, scaled by
// `branches` (unit DC gain). It returns the flat bank, the width and the group
// delay in input samples.
func polyphaseBank(s ResamplerSpec, branches int, lowerRatio float64) ([]float32, int, float64, error) {
	if !(s.PassbandFraction > 0 && s.PassbandFraction < 1) {
		return nil, 0, 0, ErrInvalidParameter
	}
	high := float64(branches)
	lower := min(lowerRatio, 1)
	pass := lower / 2 * s.PassbandFraction
	stop := lower / 2
	proto, err := lowpassPrototype(LowpassSpec{
		SampleRate: high, PassbandHz: pass, TransitionHz: stop - pass, AttenuationDB: s.AttenuationDB,
	}, maxPrototypeTaps)
	if err != nil {
		return nil, 0, 0, err
	}
	width := (len(proto) + branches - 1) / branches
	if width > MaxTaps {
		return nil, 0, 0, ErrInvalidParameter
	}
	bank := make([]float32, branches*width)
	for b := range branches {
		br := bank[b*width : (b+1)*width]
		for r := range width {
			if k := b + r*branches; k < len(proto) {
				br[width-1-r] = float32(proto[k] * high)
			}
		}
	}
	return bank, width, float64(len(proto)-1) / 2 / high, nil
}

// Rational is a polyphase resampler by L/M. Output k uses the newest input
// ⌊kM/L⌋ and branch kM mod L; time is kept in exact integers, so the output
// count over any run is exact.
type Rational struct {
	l, m  int
	width int
	delay float64
	bank  []float32
	adv   []int // inputs to advance after an output of branch p
	next  []int // branch of the following output
	line  delayLine
	pos   int // newest input index of the next output, relative to the next call
	p     int // branch of the next output
}

// NewRational returns a resampler by interpolation/decimation (reduced; each
// at most MaxRationalFactor after reduction).
func NewRational(interpolation, decimation int, s ResamplerSpec) (*Rational, error) {
	if interpolation < 1 || decimation < 1 {
		return nil, ErrInvalidParameter
	}
	g := gcd(interpolation, decimation)
	l, m := interpolation/g, decimation/g
	if l > MaxRationalFactor || m > MaxRationalFactor {
		return nil, ErrInvalidParameter
	}
	bank, width, delay, err := polyphaseBank(s, l, float64(l)/float64(m))
	if err != nil {
		return nil, err
	}
	r := &Rational{l: l, m: m, width: width, delay: delay, bank: bank,
		adv: make([]int, l), next: make([]int, l), line: newDelayLine(width)}
	for p := range l {
		r.adv[p] = (p + m) / l
		r.next[p] = (p + m) % l
	}
	return r, nil
}

// Factors returns the reduced (L, M).
func (r *Rational) Factors() (l, m int) { return r.l, r.m }

// TapsPerBranch returns the width of each polyphase branch.
func (r *Rational) TapsPerBranch() int { return r.width }

// Delay returns the group delay in input samples.
func (r *Rational) Delay() float64 { return r.delay }

// OutputsFor returns the exact number of outputs n more inputs produce.
func (r *Rational) OutputsFor(n int) int {
	t := int64(r.pos)*int64(r.l) + int64(r.p)
	span := int64(n) * int64(r.l)
	if span <= t {
		return 0
	}
	return int((span - t + int64(r.m) - 1) / int64(r.m))
}

// Reset clears the history and the phase.
func (r *Rational) Reset() { r.line.reset(); r.pos, r.p = 0, 0 }

// Process resamples src into dst and returns the outputs written and the
// inputs consumed (all of src unless dst filled up first).
func (r *Rational) Process(dst, src []complex64) (nOut, nIn int) {
	w := r.width
	pos, p := r.pos, r.p
	for off := 0; off < len(src); {
		pc := src[off:min(off+piece, len(src))]
		buf := r.line.load(pc)
		for pos < len(pc) {
			if nOut == len(dst) {
				r.line.shift(pos)
				r.pos, r.p = 0, p
				return nOut, off + pos
			}
			dst[nOut] = DotRC(r.bank[p*w:(p+1)*w], buf[pos:pos+w])
			nOut++
			pos += r.adv[p]
			p = r.next[p]
		}
		pos -= len(pc)
		r.line.shift(len(pc))
		off += len(pc)
	}
	r.pos, r.p = pos, p
	return nOut, len(src)
}

// Arbitrary resamples by any ratio in [1/4096, 64] with a bank of
// ArbitraryBranches polyphase branches and linear interpolation between the
// two branches around each output time. Time is 24.40 fixed point: the drift is
// below 2^-41 input samples per output.
type Arbitrary struct {
	ratio float64
	step  int64
	width int
	delay float64
	bank  []float32
	line  delayLine // width+1: branch 0 of the next input closes the last interval
	pos   int64     // time of the next output relative to the next call, 24.40
}

// NewArbitrary returns a resampler by ratio = output rate / input rate.
func NewArbitrary(ratio float64, s ResamplerSpec) (*Arbitrary, error) {
	if !(ratio >= 1.0/4096 && ratio <= 64) {
		return nil, ErrInvalidParameter
	}
	bank, width, delay, err := polyphaseBank(s, ArbitraryBranches, ratio)
	if err != nil {
		return nil, err
	}
	return &Arbitrary{ratio: ratio, step: int64(math.Round(float64(fracOne) / ratio)),
		width: width, delay: delay, bank: bank, line: newDelayLine(width + 1)}, nil
}

// Ratio returns the requested ratio.
func (a *Arbitrary) Ratio() float64 { return a.ratio }

// AppliedRatio returns the ratio after quantisation of the step to 2^-40.
func (a *Arbitrary) AppliedRatio() float64 { return float64(fracOne) / float64(a.step) }

// TapsPerBranch returns the width of each polyphase branch.
func (a *Arbitrary) TapsPerBranch() int { return a.width }

// Delay returns the group delay in input samples (plus one sample of look-ahead).
func (a *Arbitrary) Delay() float64 { return a.delay }

// OutputsFor returns the exact number of outputs n more inputs produce.
func (a *Arbitrary) OutputsFor(n int) int {
	span := int64(n-1) * fracOne
	if span <= a.pos {
		return 0
	}
	return int((span - a.pos + a.step - 1) / a.step)
}

// Reset clears the history and the position.
func (a *Arbitrary) Reset() { a.line.reset(); a.pos = 0 }

// Process resamples src into dst and returns the outputs written and the
// inputs consumed (all of src unless dst filled up first).
func (a *Arbitrary) Process(dst, src []complex64) (nOut, nIn int) {
	w := a.width
	pos := a.pos
	const muScale = 1.0 / float32(1<<muBits)
	const muMask = int64(1)<<muBits - 1
	for off := 0; off < len(src); {
		pc := src[off:min(off+piece, len(src))]
		buf := a.line.load(pc)
		n := int64(len(pc))
		for i := pos >> fracBits; i+1 < n; i = pos >> fracBits {
			if nOut == len(dst) {
				used := int(i + 1)
				a.line.shift(used)
				a.pos = pos - int64(used)<<fracBits
				return nOut, off + used
			}
			b := int((pos >> muBits) & (ArbitraryBranches - 1))
			mu := float32(pos&muMask) * muScale
			wnd := buf[i+1 : i+1+int64(w)+1]
			x0 := DotRC(a.bank[b*w:(b+1)*w], wnd[:w])
			var x1 complex64
			if b+1 < ArbitraryBranches {
				x1 = DotRC(a.bank[(b+1)*w:(b+2)*w], wnd[:w])
			} else {
				x1 = DotRC(a.bank[:w], wnd[1:])
			}
			dst[nOut] = x0 + complex(mu, 0)*(x1-x0)
			nOut++
			pos += a.step
		}
		pos -= n << fracBits
		a.line.shift(len(pc))
		off += len(pc)
	}
	a.pos = pos
	return nOut, len(src)
}
