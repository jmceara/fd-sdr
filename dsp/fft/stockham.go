package fft

import "git.jonis.com.br/jmaurin/fd-sdr/dsp/simd"

// radix4 runs one radix-4 Stockham pass (forward DFT kernel derived from the
// definition X[k] = Σ x[j]·W^jk split by j mod 4; Cooley-Tukey 1965):
//
//	for p < m=n/4, q < s:
//	  a,b,c,d = x[q+s·(p+0m)], x[q+s·(p+1m)], x[q+s·(p+2m)], x[q+s·(p+3m)]
//	  y[q+s·(4p+0)] = (a+c)+(b+d)
//	  y[q+s·(4p+1)] = w1·((a−c) − j(b−d))
//	  y[q+s·(4p+2)] = w2·((a+c) − (b+d))
//	  y[q+s·(4p+3)] = w3·((a−c) + j(b−d))
//
// The inverse is the same pass with b and d exchanged (j → −j) and conjugate
// twiddles. The whole pass is one SIMD kernel: simd.Radix4FirstPass for the
// first pass (s = 1, planar twiddles, outputs transposed) and
// simd.Radix4Pass for the others (q contiguous, twiddles broadcast per p).
func radix4(y, x []complex64, n, s int, tw []complex64, inv bool) {
	m := n / 4
	l := m * s // one quarter of the vector
	x0, x1, x2, x3 := x[:l], x[l:2*l], x[2*l:3*l], x[3*l:4*l]
	if inv {
		x1, x3 = x3, x1
	}
	if s == 1 {
		simd.Radix4FirstPass(y, x0, x1, x2, x3, tw[:m], tw[m:2*m], tw[2*m:3*m])
		return
	}
	simd.Radix4Pass(y, x0, x1, x2, x3, s, tw)
}

// radix2 is the last pass when log2(N) is odd: n = 2, twiddle 1.
func radix2(y, x []complex64, s int) {
	a, b := x[:s], x[s:2*s]
	y0, y1 := y[:s], y[s:2*s]
	for q := range a {
		y0[q] = a[q] + b[q]
		y1[q] = a[q] - b[q]
	}
}
