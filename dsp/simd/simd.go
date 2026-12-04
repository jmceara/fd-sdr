// Package simd holds the hot DSP kernels of the airband receiver with a pure
// Go reference ("generic") and, where available, Go-assembly versions
// selected once at start-up. No cgo: amd64 uses SSE2 as
// the baseline and AVX2+FMA when golang.org/x/sys/cpu reports them; arm64
// uses NEON. Every kernel has an equivalence test against its generic twin
// (equiv_test.go) on random data, odd lengths and unaligned slices.
//
// Exported functions are the dispatch points; the *Generic functions are the
// references and stay exported for tests and benchmarks. Each architecture
// file (dispatch_<arch>.go) implements the unexported kernels with direct
// calls (no function values), so the slices passed in never escape and
// callers keep their buffers on the stack if they want to. The `purego`
// build tag forces the generic code everywhere.
//
// Vector results differ from the generic ones only in rounding (operation
// order, float32 instead of float64 intermediates, fused multiply-add): a few
// units in the last place, bounded by the tests. CU8 and CS16 are
// bit-identical to the generic code; Power and Magnitude run the same float32
// operations (no FMA).
//
// split.go holds a second set of FFT passes (radix-4 and radix-8) that keep
// the vector in a layout of their own between the first and the last pass.
package simd

// Radix4Pass runs one radix-4 Stockham pass of stride s ≥ 1 (forward DFT
// kernel; the inverse is the same pass with b and d exchanged and conjugate
// twiddles). a, b, c, d are the four quarters of the input, each m·s long
// (m = len(a)/s groups); for p < m, q < s, with i = s·p+q and apc=a+c,
// amc=a−c, bpd=b+d, jb=j(b−d) taken at i:
//
//	y[s(4p+0)+q] = apc+bpd
//	y[s(4p+1)+q] = w1·(amc−jb)
//	y[s(4p+2)+q] = w2·(apc−bpd)
//	y[s(4p+3)+q] = w3·(amc+jb)
//
// with w1, w2, w3 = tw[3p], tw[3p+1], tw[3p+2]. y has length ≥ 4·m·s and does
// not overlap the inputs. The vector paths need s to be a multiple of their
// width (2 SSE2, 4 AVX2 — always true for s = 4^k ≥ 4 in the FFT); any other
// s runs the generic code.
func Radix4Pass(y, a, b, c, d []complex64, s int, tw []complex64) {
	radix4Pass(y, a, b, c, d, s, tw)
}

// Radix4FirstPass is Radix4Pass with s = 1 and the twiddles of group p stored
// planar (w1[p], w2[p], w3[p]): the outputs of one butterfly are adjacent,
// y[4p+k], so the vector paths transpose them before storing. m = len(a).
func Radix4FirstPass(y, a, b, c, d, w1, w2, w3 []complex64) {
	radix4FirstPass(y, a, b, c, d, w1, w2, w3)
}

// Mul writes the element-wise complex product dst[i] = a[i]·b[i] for
// i < len(dst); a and b have length ≥ len(dst) and either may alias dst. It is
// the bin × filter-response product of the channelizer.
func Mul(dst, a, b []complex64) { mul(dst, a, b) }

// MulAcc adds a[i]·b[i] to dst[i] (the pruned channelizer's combine step);
// len(a), len(b) ≥ len(dst). The NEON kernel fuses the products into the sum.
func MulAcc(dst, a, b []complex64) { mulAcc(dst, a, b) }

// Power writes dst[i] = |x[i]|²·scale for i < len(dst); len(x) ≥ len(dst).
func Power(dst []float32, x []complex64, scale float32) { power(dst, x, scale) }

// Magnitude writes dst[i] = |x[i]| for i < len(dst); len(x) ≥ len(dst).
func Magnitude(dst []float32, x []complex64) { magnitude(dst, x) }

// DotRC returns Σ taps[k]·x[k] for real taps and complex samples
// (len(x) ≥ len(taps)): the FIR inner product.
func DotRC(taps []float32, x []complex64) complex64 { return dotRC(taps, x) }

// DotRR returns Σ taps[k]·x[k] for real taps and real samples
// (len(x) ≥ len(taps)): the inner product of a FIR on real signals (audio).
func DotRR(taps, x []float32) float32 { return dotRR(taps, x) }

// FIRRRStep is a decimating FIR on real samples: dst[j] =
// DotRR(taps, x[j·step : j·step+len(taps)]) for every j of dst, step ≥ 1;
// len(x) ≥ (len(dst)−1)·step + len(taps). Each output is the same bits as
// that DotRR call.
func FIRRRStep(dst, taps, x []float32, step int) { firRRStep(dst, taps, x, step) }

// NLMS16 runs a 16-tap normalised-LMS predictor (an adaptive line
// enhancer) over len(x) samples: for each i, with the window u =
// line[i : i+16],
//
//	y[i] = w·u,  e = x[i] − y[i],  w += μ·e / (u·u + 16·x[i]² + ε) · u
//
// len(line) ≥ len(x)+15, len(y) ≥ len(x); w is updated in place. The
// vector path keeps w in registers and sums in another order than the
// generic code (and fuses the multiply-adds): equal within a few roundings
// per step.
func NLMS16(w *[16]float32, line, x, y []float32, mu, eps float32) {
	if len(x) == 0 {
		return
	}
	_, _ = line[len(x)+14], y[len(x)-1]
	nlms16(w, line, x, y, mu, eps)
}

// FIRRC filters a block: dst[j] = DotRC(taps, x[j:j+len(taps)]) for every j
// of dst; len(x) ≥ len(dst)+len(taps)−1. Each output is computed the same
// way whatever len(dst), so a stream cut into blocks anywhere gives the same
// bits. The vector path computes eight outputs per pass (the input window
// slides along the taps), so it sums in another order than DotRC: equal
// within a few roundings.
func FIRRC(dst []complex64, taps []float32, x []complex64) { firRC(dst, taps, x) }

// Horner evaluates, for each i of dst, the polynomial in w[i] whose
// coefficients are the columns of z (column c at z[c·stride:], cols of them,
// cols even ≥ 2), and multiplies it by h[i]:
//
//	dst[i] = h[i] · Σ_c w[i]^c · z[c·stride+i]
//
// by Horner's rule from the last column. With w[i] = e^(−j2π·k_i/N) this is
// one radix-cols decimation-in-time step of an N-point DFT for the bins k_i.
func Horner(dst, z []complex64, stride, cols int, w, h []complex64) {
	horner(dst, z, stride, cols, w, h)
}

// CU8 converts interleaved offset-binary 8-bit I,Q (RTL-SDR) to complex64
// (x/127.5 − 1); len(src) ≥ 2·len(dst).
func CU8(dst []complex64, src []byte) { cu8(dst, src) }

// CU8Affine converts interleaved offset-binary 8-bit I,Q (bytes u_I, u_Q)
// through an affine map, k = [aI, bI, aQ, cI, bQ]:
//
//	re = aI·u_I + bI,   im = aQ·u_Q + cI·u_I + bQ
//
// (a DC offset and an I/Q imbalance correction folded into the conversion),
// and returns the raw moments of the bytes, exact:
// [Σu_I, Σu_Q, Σu_I², Σu_Q², Σu_I·u_Q]. len(src) ≥ 2·len(dst). The outputs
// may differ from CU8AffineGeneric by an ulp (fused multiply-adds).
func CU8Affine(dst []complex64, src []byte, k [5]float32) [5]float64 { return cu8Affine(dst, src, k) }

// CU8AffineCols is CU8Affine writing sample s of src, block position
// q = p+s, to cols[(q mod 16)·stride + q/16]: the input of a filter bank
// that splits its block into 16 decimated columns (sample n to column n mod
// 16), with no separate transpose pass. cols must hold every position
// written. Same values and moments as CU8Affine.
func CU8AffineCols(cols []complex64, stride, p int, src []byte, k [5]float32) [5]float64 {
	return cu8AffineCols(cols, stride, p, src, k)
}

// CU8AffineColsNoMoments is CU8AffineCols without the moments: the same
// values in the same places, for samples whose statistics are not wanted
// (the vector path skips the products and sums, about a fifth of its work).
func CU8AffineColsNoMoments(cols []complex64, stride, p int, src []byte, k [5]float32) {
	cu8AffineColsNM(cols, stride, p, src, k)
}

// CS16 converts interleaved little-endian signed 16-bit I,Q to complex64
// (x/32768); len(src) ≥ 4·len(dst).
func CS16(dst []complex64, src []byte) { cs16(dst, src) }

// Impl reports which implementation the dispatch chose ("generic", "sse2",
// "avx2", "neon").
func Impl() string { return impl }

var impl = "generic"

// Impls lists the implementations this machine can run, best last; "generic"
// is always first.
func Impls() []string { return impls() }

// SetImpl selects an implementation from Impls and reports whether it exists.
// It is for tests and benchmarks (before/after numbers, forcing each path):
// it changes a process-wide setting without synchronisation, so call it only
// while no other goroutine uses the package.
func SetImpl(name string) bool {
	if !setImpl(name) {
		return false
	}
	impl = name
	return true
}
