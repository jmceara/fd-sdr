//go:build (!amd64 && !arm64) || purego

package simd

// Architectures without vector kernels (anything but amd64 and arm64) and any
// build with the purego tag call the generic references directly.

func radix4Pass(y, a, b, c, d []complex64, s int, tw []complex64) {
	Radix4PassGeneric(y, a, b, c, d, s, tw)
}

func radix4FirstPass(y, a, b, c, d, w1, w2, w3 []complex64) {
	Radix4FirstPassGeneric(y, a, b, c, d, w1, w2, w3)
}

const splitNative = false

func radix4FirstPassSplit(y, a, b, c, d, tw []complex64) {
	Radix4FirstPassSplitGeneric(y, a, b, c, d, tw)
}

func radix4PassSplit(y, a, b, c, d []complex64, s int, tw []complex64) {
	Radix4PassSplitGeneric(y, a, b, c, d, s, tw)
}

func radix4LastPassSplit(y, a, b, c, d []complex64) { Radix4LastPassSplitGeneric(y, a, b, c, d) }

func radix8PassSplit(y, x []complex64, step, s int, tw []complex64, inv bool) {
	Radix8PassSplitGeneric(y, x, step, s, tw, inv)
}

func radix8LastPassSplit(y, x []complex64, step int, inv bool) {
	Radix8LastPassSplitGeneric(y, x, step, inv)
}

func mul(dst, a, b []complex64)                         { MulGeneric(dst, a, b) }
func mulAcc(dst, a, b []complex64)                      { MulAccGeneric(dst, a, b) }
func power(dst []float32, x []complex64, scale float32) { PowerGeneric(dst, x, scale) }
func magnitude(dst []float32, x []complex64)            { MagnitudeGeneric(dst, x) }
func dotRC(taps []float32, x []complex64) complex64     { return DotRCGeneric(taps, x) }
func firRRStep(dst, taps, x []float32, step int)        { FIRRRStepGeneric(dst, taps, x, step) }
func nlms16(w *[16]float32, line, x, y []float32, mu, eps float32) {
	NLMS16Generic(w, line, x, y, mu, eps)
}
func dotRR(taps, x []float32) float32                      { return DotRRGeneric(taps, x) }
func cu8(dst []complex64, src []byte)                      { CU8Generic(dst, src) }
func firRC(dst []complex64, taps []float32, x []complex64) { FIRRCGeneric(dst, taps, x) }
func horner(dst, z []complex64, stride, cols int, w, h []complex64) {
	HornerGeneric(dst, z, stride, cols, w, h)
}
func cu8AffineColsNM(cols []complex64, stride, p int, src []byte, k [5]float32) {
	CU8AffineColsGeneric(cols, stride, p, src, k)
}

func cu8AffineCols(cols []complex64, stride, p int, src []byte, k [5]float32) [5]float64 {
	return CU8AffineColsGeneric(cols, stride, p, src, k)
}
func cu8Affine(dst []complex64, src []byte, k [5]float32) [5]float64 {
	return CU8AffineGeneric(dst, src, k)
}
func cs16(dst []complex64, src []byte) { CS16Generic(dst, src) }
func impls() []string                  { return []string{"generic"} }
func setImpl(name string) bool         { return name == "generic" }
