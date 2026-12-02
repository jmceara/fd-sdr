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

// Power writes dst[i] = |x[i]|²·scale for i < len(dst); len(x) ≥ len(dst).
func Power(dst []float32, x []complex64, scale float32) { power(dst, x, scale) }

// Magnitude writes dst[i] = |x[i]| for i < len(dst); len(x) ≥ len(dst).
func Magnitude(dst []float32, x []complex64) { magnitude(dst, x) }

// DotRC returns Σ taps[k]·x[k] for real taps and complex samples
// (len(x) ≥ len(taps)): the FIR inner product.
func DotRC(taps []float32, x []complex64) complex64 { return dotRC(taps, x) }

// CU8 converts interleaved offset-binary 8-bit I,Q (RTL-SDR) to complex64
// (x/127.5 − 1); len(src) ≥ 2·len(dst).
func CU8(dst []complex64, src []byte) { cu8(dst, src) }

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
