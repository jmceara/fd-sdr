// Written for this project from public literature; no third-party code.

package dsp

import (
	"math"

	"github.com/jmceara/fd-sdr/dsp/simd"
)

// iqChunk is how many samples are summed in float32 before the sums move to
// float64: short enough that float32 rounding stays far below the −60 dBc goal.
const iqChunk = 512

// IQCorrector removes the DC offset of an I/Q stream and compensates the gain
// and phase mismatch between its I and Q branches, blindly and adaptively
// (what receivers call "Correct IQ").
//
// Method — second-order blind estimation with Gram–Schmidt orthogonalisation,
// as described in M. Valkama, M. Renfors, V. Koivunen, "Advanced methods for
// I/Q imbalance compensation in communication receivers", IEEE Trans. Signal
// Processing 49(10), 2001. The wanted signal is assumed proper (circular):
// E[I²] = E[Q²] and E[I·Q] = 0, which holds for receiver noise plus any set of
// independent signals. With r = x − DC, P_I = E[rI²], P_Q = E[rQ²], C = E[rI·rQ]:
//
//	p = C/P_I                       (phase leak of I into Q)
//	g = √(P_I / (P_Q − C²/P_I))     (gain that equalises the orthogonal part)
//	y = rI + j·g·(rQ − p·rI)
//
// For rQ = G·sin(θ+φ), rI = cos θ this gives exactly y = e^{jθ}.
//
// The statistics are gathered per block in the same pass that applies the
// previous block's coefficients, then smoothed across blocks with time
// constants dcTau (offset) and iqTau (imbalance). Unlike DCBlocker's per-sample
// recursion this costs a handful of float32 operations per sample and
// subtracts a constant inside each block (no filtering of the signal itself).
// The first block after construction seeds every estimate (no start-up
// transient); RetuneDC re-seeds only the offset, which moves with the tuning.
type IQCorrector struct {
	sampleRate float64
	dcTau      float64
	iqTau      float64
	enabled    bool
	noBalance  bool // only the offset is removed

	dcI, dcQ      float64
	pII, pQQ, pIQ float64
	primedDC      bool
	primedIQ      bool

	g, h float32 // y_Q = g·rQ + h·rI
}

// NewIQCorrector returns an enabled corrector for sampleRate samples/s with
// the given time constants in seconds (each times sampleRate at least 1).
func NewIQCorrector(sampleRate, dcTau, iqTau float64) (*IQCorrector, error) {
	if !(sampleRate > 0) || math.IsInf(sampleRate, 0) {
		return nil, ErrInvalidParameter
	}
	for _, t := range []float64{dcTau, iqTau} {
		if math.IsNaN(t) || math.IsInf(t, 0) || t*sampleRate < 1 {
			return nil, ErrInvalidParameter
		}
	}
	return &IQCorrector{sampleRate: sampleRate, dcTau: dcTau, iqTau: iqTau, enabled: true, g: 1}, nil
}

// SetEnabled switches the correction. Disabled, Process still measures (DC and
// Imbalance stay current) but writes the input unchanged.
func (c *IQCorrector) SetEnabled(on bool) { c.enabled = on }

// SetBalance switches the imbalance compensation. Off, Process and ProcessCU8 only remove the DC offset (the
// imbalance is still measured). It is on by default.
func (c *IQCorrector) SetBalance(on bool) { c.noBalance = !on }

// applied returns the coefficients of y_Q = g·rQ + h·rI in use.
func (c *IQCorrector) applied() (g, h float32) {
	if c.noBalance {
		return 1, 0
	}
	return c.g, c.h
}

// Enabled reports whether Process corrects.
func (c *IQCorrector) Enabled() bool { return c.enabled }

// DC returns the current offset estimate of I and Q (full scale 1.0).
func (c *IQCorrector) DC() (i, q float64) { return c.dcI, c.dcQ }

// Imbalance returns the estimated Q/I amplitude ratio and the phase error in
// degrees (0° and 1.0 for a perfect front end).
func (c *IQCorrector) Imbalance() (gain, phaseDeg float64) {
	if c.pII <= 0 || c.pQQ <= 0 {
		return 1, 0
	}
	s := c.pIQ / math.Sqrt(c.pII*c.pQQ)
	return math.Sqrt(c.pQQ / c.pII), math.Asin(max(-1, min(1, s))) * 180 / math.Pi
}

// Reset forgets every estimate; the next block re-seeds them.
func (c *IQCorrector) Reset() {
	*c = IQCorrector{sampleRate: c.sampleRate, dcTau: c.dcTau, iqTau: c.iqTau, enabled: c.enabled, noBalance: c.noBalance, g: 1}
}

// RetuneDC re-seeds the offset from the next block and keeps the imbalance
// estimate (which barely depends on the tuned frequency).
func (c *IQCorrector) RetuneDC() { c.primedDC = false }

// Process writes the corrected samples of src into dst (dst may alias src) and
// returns min(len(dst), len(src)). It never allocates.
func (c *IQCorrector) Process(dst, src []complex64) int {
	n := min(len(dst), len(src))
	if n == 0 {
		return 0
	}
	src = src[:n]
	if !c.primedDC || !c.primedIQ {
		c.seed(src)
	}
	dcI, dcQ := float32(c.dcI), float32(c.dcQ)
	g, h := c.applied()
	var sI, sQ, sII, sQQ, sIQ float64
	for start := 0; start < n; start += iqChunk {
		end := min(start+iqChunk, n)
		var aI, aQ, aII, aQQ, aIQ float32
		if c.enabled {
			d := dst[start:end]
			for k, x := range src[start:end] {
				i := real(x) - dcI
				q := imag(x) - dcQ
				aI += i
				aQ += q
				aII += i * i
				aQQ += q * q
				aIQ += i * q
				d[k] = complex(i, g*q+h*i)
			}
		} else {
			for _, x := range src[start:end] {
				i := real(x) - dcI
				q := imag(x) - dcQ
				aI += i
				aQ += q
				aII += i * i
				aQQ += q * q
				aIQ += i * q
			}
		}
		sI += float64(aI)
		sQ += float64(aQ)
		sII += float64(aII)
		sQQ += float64(aQQ)
		sIQ += float64(aIQ)
	}
	if !c.enabled && &dst[0] != &src[0] {
		copy(dst, src)
	}
	nf := float64(n)
	mI, mQ := sI/nf, sQ/nf
	c.update(nf, mI, mQ, sII/nf-mI*mI, sQQ/nf-mQ*mQ, sIQ/nf-mI*mQ)
	return n
}

// cu8Scale is the step of an offset-binary byte: x = u·cu8Scale − 1.
const cu8Scale = 1 / 127.5

// ProcessCU8 converts interleaved offset-binary 8-bit I,Q (RTL-SDR) into dst
// and corrects it in the same pass, returning min(len(dst), len(src)/2): the
// offset and the imbalance are an affine map of the bytes, folded into the
// conversion (simd.CU8Affine), and the statistics come from the exact byte
// moments it returns. Same result as ConvertCU8 then Process, within float32
// rounding, for about the cost of the conversion alone. Disabled, or before
// the first block seeded the estimates, it is exactly ConvertCU8 then
// Process.
func (c *IQCorrector) ProcessCU8(dst []complex64, src []byte) int {
	n := min(len(dst), len(src)/2)
	if n == 0 {
		return 0
	}
	k, ok := c.CU8Map()
	if !ok {
		ConvertCU8(dst[:n], src)
		return c.Process(dst[:n], dst[:n])
	}
	c.ObserveCU8(simd.CU8Affine(dst[:n], src[:2*n], k), n)
	return n
}

// CU8Map returns the affine map of the bytes that ProcessCU8 applies, in the
// form of simd.CU8Affine, for a caller that converts elsewhere (a filter bank
// converting straight into its own layout); it must then pass the byte
// moments of the block to ObserveCU8. ok is false when the corrector is
// disabled or not seeded yet: convert plainly and call Process instead.
func (c *IQCorrector) CU8Map() (k [5]float32, ok bool) {
	if !c.enabled || !c.primedDC || !c.primedIQ {
		return k, false
	}
	// re = x_I − dcI, im = g·(x_Q − dcQ) + h·(x_I − dcI), x = u·s − 1.
	s := cu8Scale
	cg, ch := c.applied()
	g, h := float64(cg), float64(ch)
	return [5]float32{
		float32(s), float32(-1 - c.dcI),
		float32(g * s), float32(h * s), float32(-g*(1+c.dcQ) - h*(1+c.dcI)),
	}, true
}

// ObserveCU8 folds the byte moments of n samples converted with CU8Map
// ([Σu_I, Σu_Q, Σu_I², Σu_Q², Σu_I·u_Q], as simd.CU8Affine returns them)
// into the estimates.
func (c *IQCorrector) ObserveCU8(m [5]float64, n int) {
	if n <= 0 {
		return
	}
	s, nf := cu8Scale, float64(n)
	uI, uQ := m[0]/nf, m[1]/nf
	c.update(nf, s*uI-1-c.dcI, s*uQ-1-c.dcQ,
		s*s*(m[2]/nf-uI*uI), s*s*(m[3]/nf-uQ*uQ), s*s*(m[4]/nf-uI*uQ))
}

// update folds one block of nf samples into the estimates: the block's mean
// offset from the current DC estimate (mI, mQ) and its covariances.
func (c *IQCorrector) update(nf, mI, mQ, vII, vQQ, vIQ float64) {
	bdc := 1 - math.Exp(-nf/(c.dcTau*c.sampleRate))
	biq := 1 - math.Exp(-nf/(c.iqTau*c.sampleRate))
	c.dcI += bdc * mI
	c.dcQ += bdc * mQ
	c.pII += biq * (vII - c.pII)
	c.pQQ += biq * (vQQ - c.pQQ)
	c.pIQ += biq * (vIQ - c.pIQ)
	c.coefficients()
}

// seed sets the unprimed estimates straight from the block.
func (c *IQCorrector) seed(src []complex64) {
	var sI, sQ, sII, sQQ, sIQ float64
	for _, x := range src {
		i, q := float64(real(x)), float64(imag(x))
		sI += i
		sQ += q
		sII += i * i
		sQQ += q * q
		sIQ += i * q
	}
	nf := float64(len(src))
	mI, mQ := sI/nf, sQ/nf
	if !c.primedDC {
		c.dcI, c.dcQ, c.primedDC = mI, mQ, true
	}
	if !c.primedIQ {
		c.pII, c.pQQ, c.pIQ = sII/nf-mI*mI, sQQ/nf-mQ*mQ, sIQ/nf-mI*mQ
		c.primedIQ = true
		c.coefficients()
	}
}

// coefficients derives g and h from the smoothed moments; a degenerate or
// implausible estimate (silence, a lone real signal) leaves Q untouched.
func (c *IQCorrector) coefficients() {
	c.g, c.h = 1, 0
	if !(c.pII > 1e-12) {
		return
	}
	p := c.pIQ / c.pII
	d := c.pQQ - c.pIQ*p
	if !(d > 0) || math.Abs(p) > 0.5 {
		return
	}
	g := math.Sqrt(c.pII / d)
	if g < 0.5 || g > 2 {
		return
	}
	c.g, c.h = float32(g), float32(-g*p)
}
