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

func mul(dst, a, b []complex64)                         { MulGeneric(dst, a, b) }
func power(dst []float32, x []complex64, scale float32) { PowerGeneric(dst, x, scale) }
func magnitude(dst []float32, x []complex64)            { MagnitudeGeneric(dst, x) }
func dotRC(taps []float32, x []complex64) complex64     { return DotRCGeneric(taps, x) }
func cu8(dst []complex64, src []byte)                   { CU8Generic(dst, src) }
func cs16(dst []complex64, src []byte)                  { CS16Generic(dst, src) }
func impls() []string                                   { return []string{"generic"} }
func setImpl(name string) bool                          { return name == "generic" }
