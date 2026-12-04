//go:build !purego

// arm64 NEON kernels of package simd (NEON/ASIMD is part of the base
// architecture: every 64-bit Raspberry Pi 3/4/5). Every function takes
// pointers and a count that is a whole number of vector blocks (the Go
// wrappers in dispatch_arm64.go handle the tail) and uses post-indexed
// loads/stores with no alignment requirement. R18 (platform), R26..R30 and
// the stack are not touched; all vector registers are scratch in ABI0.
//
// Complex data is split with LD2 (re in one register, im in the next: four
// complex values per register pair) and merged back with ST2, so a complex
// product needs no shuffle: re = xr·wr − xi·wi, im = xr·wi + xi·wr
// (FMUL, FMUL, FMLS, FMLA).
//
// The Go assembler has no floating-point vector arithmetic (FADD, FMUL, …):
// those instructions are emitted with the WORD macros below, one per A64
// encoding (Arm ARM C7.2), with register numbers as arguments in ARM operand
// order (destination first). `go tool objdump` decodes every one of them.
//
// The FIR dot product (dotRCNEON) is ported from SatWebReceiver
// crates/swr-dsp/src/simd.rs neon::dot_real_complex (relicensed under Apache-2.0 by its author): LD2 splits four samples, one FMLA per component, rotating
// accumulators.

#include "textflag.h"

// fadd/fsub/fmul/fdiv/fmla/fmls Vd.4S, Vn.4S, Vm.4S
#define FADD4S(d, n, m) WORD $(0x4E20D400 | ((m)<<16) | ((n)<<5) | (d))
#define FSUB4S(d, n, m) WORD $(0x4EA0D400 | ((m)<<16) | ((n)<<5) | (d))
#define FMUL4S(d, n, m) WORD $(0x6E20DC00 | ((m)<<16) | ((n)<<5) | (d))
#define FMLA4S(d, n, m) WORD $(0x4E20CC00 | ((m)<<16) | ((n)<<5) | (d))
#define FMLS4S(d, n, m) WORD $(0x4EA0CC00 | ((m)<<16) | ((n)<<5) | (d))

// fmul/fmla/fmls Vd.4S, Vn.4S, Vm.S[i] (by element, i = 0..3)
#define FMULE(d, n, m, i) WORD $(0x4F809000 | (((i)&1)<<21) | (((i)>>1)<<11) | ((m)<<16) | ((n)<<5) | (d))
#define FMLAE(d, n, m, i) WORD $(0x4F801000 | (((i)&1)<<21) | (((i)>>1)<<11) | ((m)<<16) | ((n)<<5) | (d))
#define FMLSE(d, n, m, i) WORD $(0x4F805000 | (((i)&1)<<21) | (((i)>>1)<<11) | ((m)<<16) | ((n)<<5) | (d))

// fsqrt Vd.4S, Vn.4S
#define FSQRT4S(d, n) WORD $(0x6EA1F800 | ((n)<<5) | (d))

// ucvtf Vd.4S, Vn.4S (unsigned integer → float)
#define UCVTF4S(d, n) WORD $(0x6E21D800 | ((n)<<5) | (d))

// scvtf Vd.4S, Vn.4S, #15 (signed fixed point Q15 → float: x·2^−15, exact)
#define SCVTF4SQ15(d, n) WORD $(0x4F31E400 | ((n)<<5) | (d))

// sxtl Vd.4S, Vn.4H / sxtl2 Vd.4S, Vn.8H (sshll #0)
#define SXTL4S(d, n) WORD $(0x0F10A400 | ((n)<<5) | (d))
#define SXTL24S(d, n) WORD $(0x4F10A400 | ((n)<<5) | (d))

// faddp Vd.4S, Vn.4S, Vm.4S / faddp Sd, Vn.2S
#define FADDP4S(d, n, m) WORD $(0x6E20D400 | ((m)<<16) | ((n)<<5) | (d))
#define FADDP2S(d, n) WORD $(0x7E30D800 | ((n)<<5) | (d))

// ------------------------------------------------------------------ Radix-4
//
// Butterfly on split registers (re, im), four butterflies per step:
//   apc = a+c, amc = a−c, bpd = b+d, bmd = b−d, j·bmd = (−bmd.i, bmd.r)
//   t0 = apc+bpd, t1 = w1·(amc − j·bmd), t2 = w2·(apc−bpd), t3 = w3·(amc + j·bmd)
//   amc − j·bmd = (amc.r + bmd.i, amc.i − bmd.r); amc + j·bmd = (amc.r − bmd.i, amc.i + bmd.r)

// func radix4PassNEON(y, a, b, c, d *complex64, s, m int, tw *complex64)
// m groups of s butterflies (s a multiple of 4, m ≥ 1); group p reads
// a..d[s·p+q] (the input pointers just run on) and writes y[s·(4p+k)+q]; its
// twiddles tw[3p..3p+2] stay in V16/V17 and are used by element.
TEXT ·radix4PassNEON(SB), NOSPLIT, $0-64
	MOVD y+0(FP), R0
	MOVD a+8(FP), R1
	MOVD b+16(FP), R2
	MOVD c+24(FP), R3
	MOVD d+32(FP), R4
	MOVD s+40(FP), R5
	MOVD m+48(FP), R6
	MOVD tw+56(FP), R7
	LSL  $3, R5, R5     // bytes of one row of s samples
	ADD  R5, R0, R8     // o1
	ADD  R5, R8, R9     // o2
	ADD  R5, R9, R10    // o3
	ADD  R5, R5, R11
	ADD  R5, R11, R11   // 3 rows: from the end of a row to the next group

group:
	VLD1  (R7), [V16.S4] // w1r w1i w2r w2i
	FMOVD 16(R7), F17    // w3r w3i
	ADD   $24, R7
	MOVD  R5, R12

inner:
	VLD2.P 32(R1), [V0.S4, V1.S4]
	VLD2.P 32(R2), [V2.S4, V3.S4]
	VLD2.P 32(R3), [V4.S4, V5.S4]
	VLD2.P 32(R4), [V6.S4, V7.S4]
	FADD4S(8, 0, 4)    // apc
	FADD4S(9, 1, 5)
	FSUB4S(10, 0, 4)   // amc
	FSUB4S(11, 1, 5)
	FADD4S(12, 2, 6)   // bpd
	FADD4S(13, 3, 7)
	FSUB4S(14, 2, 6)   // bmd
	FSUB4S(15, 3, 7)
	FADD4S(18, 8, 12)  // t0
	FADD4S(19, 9, 13)
	FSUB4S(20, 8, 12)  // u2 = apc − bpd
	FSUB4S(21, 9, 13)
	FADD4S(22, 10, 15) // u1 = amc − j·bmd
	FSUB4S(23, 11, 14)
	FSUB4S(24, 10, 15) // u3 = amc + j·bmd
	FADD4S(25, 11, 14)
	FMULE(26, 22, 16, 0) // t1 = w1·u1
	FMULE(27, 22, 16, 1)
	FMULE(28, 20, 16, 2) // t2 = w2·u2
	FMULE(29, 20, 16, 3)
	FMULE(30, 24, 17, 0) // t3 = w3·u3
	FMULE(31, 24, 17, 1)
	VST2.P [V18.S4, V19.S4], 32(R0)
	FMLSE(26, 23, 16, 1)
	FMLAE(27, 23, 16, 0)
	FMLSE(28, 21, 16, 3)
	FMLAE(29, 21, 16, 2)
	FMLSE(30, 25, 17, 1)
	FMLAE(31, 25, 17, 0)
	VST2.P [V26.S4, V27.S4], 32(R8)
	VST2.P [V28.S4, V29.S4], 32(R9)
	VST2.P [V30.S4, V31.S4], 32(R10)
	SUBS   $32, R12, R12
	BNE    inner

	ADD  R11, R0
	ADD  R11, R8
	ADD  R11, R9
	ADD  R11, R10
	SUBS $1, R6, R6
	BNE  group
	RET

// func radix4FirstNEON(y, a, b, c, d, w1, w2, w3 *complex64, n int)
// First pass (s = 1): four butterflies per step with their own (planar)
// twiddles. The outputs y[4p..4p+3] of one butterfly are adjacent: ZIP1/ZIP2
// rebuild complex pairs and two ST4 of 64-bit elements interleave t0..t3.
TEXT ·radix4FirstNEON(SB), NOSPLIT, $0-72
	MOVD y+0(FP), R0
	MOVD a+8(FP), R1
	MOVD b+16(FP), R2
	MOVD c+24(FP), R3
	MOVD d+32(FP), R4
	MOVD w1+40(FP), R5
	MOVD w2+48(FP), R6
	MOVD w3+56(FP), R7
	MOVD n+64(FP), R8
	CBZ  R8, done

loop:
	VLD2.P 32(R1), [V0.S4, V1.S4]
	VLD2.P 32(R2), [V2.S4, V3.S4]
	VLD2.P 32(R3), [V4.S4, V5.S4]
	VLD2.P 32(R4), [V6.S4, V7.S4]
	VLD2.P 32(R5), [V16.S4, V17.S4] // w1
	VLD2.P 32(R6), [V18.S4, V19.S4] // w2
	VLD2.P 32(R7), [V20.S4, V21.S4] // w3
	FADD4S(8, 0, 4)    // apc
	FADD4S(9, 1, 5)
	FSUB4S(10, 0, 4)   // amc
	FSUB4S(11, 1, 5)
	FADD4S(12, 2, 6)   // bpd
	FADD4S(13, 3, 7)
	FSUB4S(14, 2, 6)   // bmd
	FSUB4S(15, 3, 7)
	FADD4S(22, 8, 12)  // t0
	FADD4S(23, 9, 13)
	FSUB4S(24, 8, 12)  // u2
	FSUB4S(25, 9, 13)
	FADD4S(26, 10, 15) // u1
	FSUB4S(27, 11, 14)
	FSUB4S(28, 10, 15) // u3
	FADD4S(29, 11, 14)
	FMUL4S(0, 26, 16)  // t1 = w1·u1
	FMUL4S(1, 26, 17)
	FMUL4S(2, 24, 18)  // t2 = w2·u2
	FMUL4S(3, 24, 19)
	FMUL4S(4, 28, 20)  // t3 = w3·u3
	FMUL4S(5, 28, 21)
	VZIP1  V23.S4, V22.S4, V8.S4  // t0[p0] t0[p1]
	VZIP2  V23.S4, V22.S4, V12.S4 // t0[p2] t0[p3]
	FMLS4S(0, 27, 17)
	FMLA4S(1, 27, 16)
	FMLS4S(2, 25, 19)
	FMLA4S(3, 25, 18)
	FMLS4S(4, 29, 21)
	FMLA4S(5, 29, 20)
	VZIP1  V1.S4, V0.S4, V9.S4
	VZIP2  V1.S4, V0.S4, V13.S4
	VZIP1  V3.S4, V2.S4, V10.S4
	VZIP2  V3.S4, V2.S4, V14.S4
	VZIP1  V5.S4, V4.S4, V11.S4
	VZIP2  V5.S4, V4.S4, V15.S4
	VST4.P [V8.D2, V9.D2, V10.D2, V11.D2], 64(R0)     // y[4p0..4p0+3], y[4p1..]
	VST4.P [V12.D2, V13.D2, V14.D2, V15.D2], 64(R0)
	SUBS   $4, R8, R8
	BNE    loop

done:
	RET

// ------------------------------------------------------------- Split layout
//
// The passes below keep the vector in the split layout between them (simd.go):
// every four complex values are stored as four real parts then four imaginary
// parts, so a pass loads and stores whole registers (LD1/ST1) where the
// interleaved layout needs LD2/ST2. On a Cortex-A72 a vector float operation
// takes a cycle, a 128-bit load one and a 128-bit store two; LD2 and ST2 each
// add about one more, which is a fifth of a radix-4 pass. The first pass
// reads interleaved input and the last pass writes interleaved output.

// R4BFLY: a, b, c, d in (V0,V1) (V2,V3) (V4,V5) (V6,V7) as (re, im); leaves
// t0 = apc+bpd in (V18,V19), u2 = apc−bpd in (V20,V21), u1 = amc − j·bmd in
// (V22,V23), u3 = amc + j·bmd in (V24,V25).
#define R4BFLY \
	FADD4S(8, 0, 4); \
	FADD4S(9, 1, 5); \
	FSUB4S(10, 0, 4); \
	FSUB4S(11, 1, 5); \
	FADD4S(12, 2, 6); \
	FADD4S(13, 3, 7); \
	FSUB4S(14, 2, 6); \
	FSUB4S(15, 3, 7); \
	FADD4S(18, 8, 12); \
	FADD4S(19, 9, 13); \
	FSUB4S(20, 8, 12); \
	FSUB4S(21, 9, 13); \
	FADD4S(22, 10, 15); \
	FSUB4S(23, 11, 14); \
	FSUB4S(24, 10, 15); \
	FADD4S(25, 11, 14)

// func radix4FirstSplitNEON(y, a, b, c, d, tw *complex64, n int)
// First pass (s = 1): interleaved input, four butterflies per step with their
// own twiddles (tw in the split layout: w1, w2, w3 of four butterflies are
// six registers in a row). The outputs y[4p..4p+3] of one butterfly are one
// split block: two 4×4 transposes (ZIP1/ZIP2 twice) put the four real parts
// and the four imaginary parts of each butterfly in a register each.
TEXT ·radix4FirstSplitNEON(SB), NOSPLIT, $0-56
	MOVD y+0(FP), R0
	MOVD a+8(FP), R1
	MOVD b+16(FP), R2
	MOVD c+24(FP), R3
	MOVD d+32(FP), R4
	MOVD tw+40(FP), R5
	MOVD n+48(FP), R8
	CBZ  R8, fsdone

fsloop:
	VLD2.P 32(R1), [V0.S4, V1.S4]
	VLD2.P 32(R2), [V2.S4, V3.S4]
	VLD2.P 32(R3), [V4.S4, V5.S4]
	VLD2.P 32(R4), [V6.S4, V7.S4]
	VLD1.P 64(R5), [V26.S4, V27.S4, V28.S4, V29.S4] // w1 (re, im), w2
	VLD1.P 32(R5), [V30.S4, V31.S4]                 // w3
	R4BFLY
	FMUL4S(0, 22, 26)  // t1 = w1·u1
	FMUL4S(1, 22, 27)
	FMUL4S(2, 20, 28)  // t2 = w2·u2
	FMUL4S(3, 20, 29)
	FMUL4S(4, 24, 30)  // t3 = w3·u3
	FMUL4S(5, 24, 31)
	FMLS4S(0, 23, 27)
	FMLA4S(1, 23, 26)
	FMLS4S(2, 21, 29)
	FMLA4S(3, 21, 28)
	FMLS4S(4, 25, 31)
	FMLA4S(5, 25, 30)
	VZIP1  V2.S4, V18.S4, V24.S4  // re: t0[p0] t2[p0] t0[p1] t2[p1]
	VZIP2  V2.S4, V18.S4, V25.S4
	VZIP1  V4.S4, V0.S4, V26.S4   // re: t1[p0] t3[p0] t1[p1] t3[p1]
	VZIP2  V4.S4, V0.S4, V27.S4
	VZIP1  V3.S4, V19.S4, V28.S4  // im
	VZIP2  V3.S4, V19.S4, V29.S4
	VZIP1  V5.S4, V1.S4, V30.S4
	VZIP2  V5.S4, V1.S4, V31.S4
	VZIP1  V26.S4, V24.S4, V8.S4  // re of y[4p0..4p0+3]
	VZIP1  V30.S4, V28.S4, V9.S4  // im of y[4p0..4p0+3]
	VZIP2  V26.S4, V24.S4, V10.S4 // p1
	VZIP2  V30.S4, V28.S4, V11.S4
	VZIP1  V27.S4, V25.S4, V12.S4 // p2
	VZIP1  V31.S4, V29.S4, V13.S4
	VZIP2  V27.S4, V25.S4, V14.S4 // p3
	VZIP2  V31.S4, V29.S4, V15.S4
	VST1.P [V8.S4, V9.S4, V10.S4, V11.S4], 64(R0)
	VST1.P [V12.S4, V13.S4, V14.S4, V15.S4], 64(R0)
	SUBS   $4, R8, R8
	BNE    fsloop

fsdone:
	RET

// func radix4PassSplitNEON(y, a, b, c, d *complex64, s, m int, tw *complex64)
// radix4PassNEON on the split layout: m groups of s butterflies (s a multiple
// of 4, m ≥ 1), twiddles tw[3p..3p+2] by element.
TEXT ·radix4PassSplitNEON(SB), NOSPLIT, $0-64
	MOVD y+0(FP), R0
	MOVD a+8(FP), R1
	MOVD b+16(FP), R2
	MOVD c+24(FP), R3
	MOVD d+32(FP), R4
	MOVD s+40(FP), R5
	MOVD m+48(FP), R6
	MOVD tw+56(FP), R7
	LSL  $3, R5, R5     // bytes of one row of s samples
	ADD  R5, R0, R8     // o1
	ADD  R5, R8, R9     // o2
	ADD  R5, R9, R10    // o3
	ADD  R5, R5, R11
	ADD  R5, R11, R11   // 3 rows: from the end of a row to the next group

psgroup:
	VLD1  (R7), [V16.S4] // w1r w1i w2r w2i
	FMOVD 16(R7), F17    // w3r w3i
	ADD   $24, R7
	MOVD  R5, R12

psinner:
	VLD1.P 32(R1), [V0.S4, V1.S4]
	VLD1.P 32(R2), [V2.S4, V3.S4]
	VLD1.P 32(R3), [V4.S4, V5.S4]
	VLD1.P 32(R4), [V6.S4, V7.S4]
	R4BFLY
	FMULE(26, 22, 16, 0) // t1 = w1·u1
	FMULE(27, 22, 16, 1)
	FMULE(28, 20, 16, 2) // t2 = w2·u2
	FMULE(29, 20, 16, 3)
	FMULE(30, 24, 17, 0) // t3 = w3·u3
	FMULE(31, 24, 17, 1)
	VST1.P [V18.S4, V19.S4], 32(R0)
	FMLSE(26, 23, 16, 1)
	FMLAE(27, 23, 16, 0)
	FMLSE(28, 21, 16, 3)
	FMLAE(29, 21, 16, 2)
	FMLSE(30, 25, 17, 1)
	FMLAE(31, 25, 17, 0)
	VST1.P [V26.S4, V27.S4], 32(R8)
	VST1.P [V28.S4, V29.S4], 32(R9)
	VST1.P [V30.S4, V31.S4], 32(R10)
	SUBS   $32, R12, R12
	BNE    psinner

	ADD  R11, R0
	ADD  R11, R8
	ADD  R11, R9
	ADD  R11, R10
	SUBS $1, R6, R6
	BNE  psgroup
	RET

// func radix4LastSplitNEON(y, a, b, c, d *complex64, s int)
// The last pass of a transform: one group of s butterflies (s a multiple of
// 4) whose twiddles are all 1, so nothing is multiplied; split input,
// interleaved output y[k·s+q].
TEXT ·radix4LastSplitNEON(SB), NOSPLIT, $0-48
	MOVD y+0(FP), R0
	MOVD a+8(FP), R1
	MOVD b+16(FP), R2
	MOVD c+24(FP), R3
	MOVD d+32(FP), R4
	MOVD s+40(FP), R5
	LSL  $3, R5, R5
	ADD  R5, R0, R8
	ADD  R5, R8, R9
	ADD  R5, R9, R10

lsloop:
	VLD1.P 32(R1), [V0.S4, V1.S4]
	VLD1.P 32(R2), [V2.S4, V3.S4]
	VLD1.P 32(R3), [V4.S4, V5.S4]
	VLD1.P 32(R4), [V6.S4, V7.S4]
	R4BFLY
	VST2.P [V18.S4, V19.S4], 32(R0)
	VST2.P [V22.S4, V23.S4], 32(R8)
	VST2.P [V20.S4, V21.S4], 32(R9)
	VST2.P [V24.S4, V25.S4], 32(R10)
	SUBS   $32, R5, R5
	BNE    lsloop
	RET

// ------------------------------------------------------------------ Radix-8
//
// One radix-8 pass does the work of a radix-4 and a radix-2 pass with a single
// load and store of the vector, and stores are the expensive part of a pass
// (see above). The 8-point DFT is the textbook split (Cooley-Tukey 1965):
// sums and differences of x[j], x[j+4], a 4-point DFT of the sums (even bins)
// and one of the differences rotated by e^(−2πi·j/8) (odd bins):
//
//   a_j = x_j + x_{j+4}, b_j = x_j − x_{j+4}                    (j = 0..3)
//   c0 = a0+a2, c1 = a0−a2, c2 = a1+a3, c3 = a1−a3
//   X0 = c0+c2, X4 = c0−c2, X2 = c1 − j·c3, X6 = c1 + j·c3
//   d0 = b0 − j·b2, d1 = b0 + j·b2, e = b1−b3, f = b1+b3
//   X1 = d0 + r·(e − j·f), X5 = d0 − r·(e − j·f)                (r = 1/√2)
//   X3 = d1 − r·(e + j·f), X7 = d1 + r·(e + j·f)
//
// R8BFLY: x_k in (V(2k), V(2k+1)) as (re, im), r in V27; leaves
// X0 = (V12,V13), X1 = (V0,V1), X2 = (V10,V11), X3 = (V20,V21),
// X4 = (V14,V15), X5 = (V4,V5), X6 = (V18,V19), X7 = (V22,V23).
// In order: a0 b0 a1 b1 a2 b2 a3 b3, c0 c1 c2 c3, X0 X4 X2 X6, d0 d1, e f,
// e−j·f, e+j·f, the two products by r, X1 X5 X3 X7.
#define R8BFLY \
	FADD4S(16, 0, 8); \
	FADD4S(17, 1, 9); \
	FSUB4S(0, 0, 8); \
	FSUB4S(1, 1, 9); \
	FADD4S(8, 2, 10); \
	FADD4S(9, 3, 11); \
	FSUB4S(2, 2, 10); \
	FSUB4S(3, 3, 11); \
	FADD4S(10, 4, 12); \
	FADD4S(11, 5, 13); \
	FSUB4S(4, 4, 12); \
	FSUB4S(5, 5, 13); \
	FADD4S(12, 6, 14); \
	FADD4S(13, 7, 15); \
	FSUB4S(6, 6, 14); \
	FSUB4S(7, 7, 15); \
	FADD4S(14, 16, 10); \
	FADD4S(15, 17, 11); \
	FSUB4S(16, 16, 10); \
	FSUB4S(17, 17, 11); \
	FADD4S(10, 8, 12); \
	FADD4S(11, 9, 13); \
	FSUB4S(8, 8, 12); \
	FSUB4S(9, 9, 13); \
	FADD4S(12, 14, 10); \
	FADD4S(13, 15, 11); \
	FSUB4S(14, 14, 10); \
	FSUB4S(15, 15, 11); \
	FADD4S(10, 16, 9); \
	FSUB4S(11, 17, 8); \
	FSUB4S(18, 16, 9); \
	FADD4S(19, 17, 8); \
	FADD4S(8, 0, 5); \
	FSUB4S(9, 1, 4); \
	FSUB4S(16, 0, 5); \
	FADD4S(17, 1, 4); \
	FSUB4S(0, 2, 6); \
	FSUB4S(1, 3, 7); \
	FADD4S(4, 2, 6); \
	FADD4S(5, 3, 7); \
	FADD4S(2, 0, 5); \
	FSUB4S(3, 1, 4); \
	FSUB4S(6, 0, 5); \
	FADD4S(7, 1, 4); \
	FMUL4S(2, 2, 27); \
	FMUL4S(3, 3, 27); \
	FMUL4S(6, 6, 27); \
	FMUL4S(7, 7, 27); \
	FADD4S(0, 8, 2); \
	FADD4S(1, 9, 3); \
	FSUB4S(4, 8, 2); \
	FSUB4S(5, 9, 3); \
	FSUB4S(20, 16, 6); \
	FSUB4S(21, 17, 7); \
	FADD4S(22, 16, 6); \
	FADD4S(23, 17, 7)

// R8SETUP: R0 = y, R8 = x, R21 = distance between two parts of x in bytes,
// R17 = s, R20 = inv on entry. Leaves the row size in bytes in R17, the input
// pointers x_0..x_7 in R8..R15 (x_k and x_{8−k} exchanged for the inverse),
// the output rows in R0..R7 and r in V27.
#define R8SETUP \
	LSL  $3, R17, R17; \
	ADD  R21, R8, R9; \
	ADD  R21, R9, R10; \
	ADD  R21, R10, R11; \
	ADD  R21, R11, R12; \
	ADD  R21, R12, R13; \
	ADD  R21, R13, R14; \
	ADD  R21, R14, R15; \
	CBZ  R20, 10(PC); \
	MOVD R9, R22; \
	MOVD R15, R9; \
	MOVD R22, R15; \
	MOVD R10, R22; \
	MOVD R14, R10; \
	MOVD R22, R14; \
	MOVD R11, R22; \
	MOVD R13, R11; \
	MOVD R22, R13; \
	ADD  R17, R0, R1; \
	ADD  R17, R1, R2; \
	ADD  R17, R2, R3; \
	ADD  R17, R3, R4; \
	ADD  R17, R4, R5; \
	ADD  R17, R5, R6; \
	ADD  R17, R6, R7; \
	MOVD $0x3F3504F3, R22; \
	VMOV R22, V27.S4

#define R8LOAD \
	VLD1.P 32(R8), [V0.S4, V1.S4]; \
	VLD1.P 32(R9), [V2.S4, V3.S4]; \
	VLD1.P 32(R10), [V4.S4, V5.S4]; \
	VLD1.P 32(R11), [V6.S4, V7.S4]; \
	VLD1.P 32(R12), [V8.S4, V9.S4]; \
	VLD1.P 32(R13), [V10.S4, V11.S4]; \
	VLD1.P 32(R14), [V12.S4, V13.S4]; \
	VLD1.P 32(R15), [V14.S4, V15.S4]

// func radix8PassSplitNEON(y, x *complex64, step, s, m int, tw *complex64, inv int)
// m groups of s butterflies (s a multiple of 4, m ≥ 1) on the eight parts of
// x, step values apart, split layout in and out; group p writes
// y[s·(8p+k)+q] = tw[7p+k−1]·X_k. The seven twiddles of a group stay in
// V28..V31 and are used by element.
TEXT ·radix8PassSplitNEON(SB), NOSPLIT, $0-56
	MOVD y+0(FP), R0
	MOVD x+8(FP), R8
	MOVD step+16(FP), R21
	MOVD s+24(FP), R17
	MOVD m+32(FP), R19
	MOVD tw+40(FP), R16
	MOVD inv+48(FP), R20
	LSL  $3, R21, R21
	R8SETUP
	LSL  $3, R17, R21
	SUB  R17, R21, R21 // 7 rows: from the end of a row to the next group

r8group:
	VLD1  (R16), [V28.S4, V29.S4, V30.S4] // w1 w2 | w3 w4 | w5 w6
	FMOVD 48(R16), F31                    // w7
	ADD   $56, R16
	MOVD  R17, R20

r8inner:
	R8LOAD
	R8BFLY
	FMULE(2, 0, 28, 0)   // y1 = w1·X1
	FMULE(3, 0, 28, 1)
	FMULE(6, 10, 28, 2)  // y2 = w2·X2
	FMULE(7, 10, 28, 3)
	FMULE(8, 20, 29, 0)  // y3 = w3·X3
	FMULE(9, 20, 29, 1)
	FMULE(16, 14, 29, 2) // y4 = w4·X4
	FMULE(17, 14, 29, 3)
	VST1.P [V12.S4, V13.S4], 32(R0)
	FMLSE(2, 1, 28, 1)
	FMLAE(3, 1, 28, 0)
	FMLSE(6, 11, 28, 3)
	FMLAE(7, 11, 28, 2)
	FMLSE(8, 21, 29, 1)
	FMLAE(9, 21, 29, 0)
	FMLSE(16, 15, 29, 3)
	FMLAE(17, 15, 29, 2)
	VST1.P [V2.S4, V3.S4], 32(R1)
	FMULE(24, 4, 30, 0)  // y5 = w5·X5
	FMULE(25, 4, 30, 1)
	FMULE(0, 18, 30, 2)  // y6 = w6·X6
	FMULE(1, 18, 30, 3)
	FMULE(10, 22, 31, 0) // y7 = w7·X7
	FMULE(11, 22, 31, 1)
	VST1.P [V6.S4, V7.S4], 32(R2)
	VST1.P [V8.S4, V9.S4], 32(R3)
	FMLSE(24, 5, 30, 1)
	FMLAE(25, 5, 30, 0)
	FMLSE(0, 19, 30, 3)
	FMLAE(1, 19, 30, 2)
	FMLSE(10, 23, 31, 1)
	FMLAE(11, 23, 31, 0)
	VST1.P [V16.S4, V17.S4], 32(R4)
	VST1.P [V24.S4, V25.S4], 32(R5)
	VST1.P [V0.S4, V1.S4], 32(R6)
	VST1.P [V10.S4, V11.S4], 32(R7)
	SUBS   $32, R20, R20
	BNE    r8inner

	ADD  R21, R0
	ADD  R21, R1
	ADD  R21, R2
	ADD  R21, R3
	ADD  R21, R4
	ADD  R21, R5
	ADD  R21, R6
	ADD  R21, R7
	SUBS $1, R19, R19
	BNE  r8group
	RET

// func radix8LastSplitNEON(y, x *complex64, step, s, inv int)
// The last pass of a transform: one group of s butterflies (s a multiple of
// 4) whose twiddles are all 1, so y[k·s+q] = X_k with no multiplication;
// split input (parts step values apart), interleaved output.
TEXT ·radix8LastSplitNEON(SB), NOSPLIT, $0-40
	MOVD y+0(FP), R0
	MOVD x+8(FP), R8
	MOVD step+16(FP), R21
	MOVD s+24(FP), R17
	MOVD inv+32(FP), R20
	LSL  $3, R21, R21
	R8SETUP
	MOVD R17, R20

r8last:
	R8LOAD
	R8BFLY
	VST2.P [V12.S4, V13.S4], 32(R0)
	VST2.P [V0.S4, V1.S4], 32(R1)
	VST2.P [V10.S4, V11.S4], 32(R2)
	VST2.P [V20.S4, V21.S4], 32(R3)
	VST2.P [V14.S4, V15.S4], 32(R4)
	VST2.P [V4.S4, V5.S4], 32(R5)
	VST2.P [V18.S4, V19.S4], 32(R6)
	VST2.P [V22.S4, V23.S4], 32(R7)
	SUBS   $32, R20, R20
	BNE    r8last
	RET

// ------------------------------------------------------------------ Mul

// func mulNEON(dst, a, b *complex64, n int)
// Four products per step; dst may alias a or b (a block is loaded before it
// is stored).
TEXT ·mulNEON(SB), NOSPLIT, $0-32
	MOVD dst+0(FP), R0
	MOVD a+8(FP), R1
	MOVD b+16(FP), R2
	MOVD n+24(FP), R3
	CBZ  R3, done

loop:
	VLD2.P 32(R1), [V0.S4, V1.S4]
	VLD2.P 32(R2), [V2.S4, V3.S4]
	FMUL4S(4, 0, 2)    // ar·br
	FMUL4S(5, 0, 3)    // ar·bi
	FMLS4S(4, 1, 3)    // − ai·bi
	FMLA4S(5, 1, 2)    // + ai·br
	VST2.P [V4.S4, V5.S4], 32(R0)
	SUBS   $4, R3, R3
	BNE    loop

done:
	RET

// func mulAccNEON(dst, a, b *complex64, n int): dst += a·b, fused.
TEXT ·mulAccNEON(SB), NOSPLIT, $0-32
	MOVD dst+0(FP), R0
	MOVD a+8(FP), R1
	MOVD b+16(FP), R2
	MOVD n+24(FP), R3
	MOVD R0, R4 // reads dst; R0 writes it
	CBZ  R3, done

loop:
	VLD2.P 32(R1), [V0.S4, V1.S4]
	VLD2.P 32(R2), [V2.S4, V3.S4]
	VLD2.P 32(R4), [V4.S4, V5.S4]
	FMLA4S(4, 0, 2)    // + ar·br
	FMLA4S(5, 0, 3)    // + ar·bi
	FMLS4S(4, 1, 3)    // − ai·bi
	FMLA4S(5, 1, 2)    // + ai·br
	VST2.P [V4.S4, V5.S4], 32(R0)
	SUBS   $4, R3, R3
	BNE    loop

done:
	RET

// ------------------------------------------------------------------ Power, Magnitude
// Same float32 operations as the generic code (no FMA): re², im², sum.

// func powerNEON(dst *float32, x *complex64, n int, scale float32)
TEXT ·powerNEON(SB), NOSPLIT, $0-28
	MOVD  dst+0(FP), R0
	MOVD  x+8(FP), R1
	MOVD  n+16(FP), R2
	FMOVS scale+24(FP), F16
	CBZ   R2, done

loop:
	VLD2.P 32(R1), [V0.S4, V1.S4]
	FMUL4S(2, 0, 0)
	FMUL4S(3, 1, 1)
	FADD4S(2, 2, 3)
	FMULE(2, 2, 16, 0)
	VST1.P [V2.S4], 16(R0)
	SUBS   $4, R2, R2
	BNE    loop

done:
	RET

// func magnitudeNEON(dst *float32, x *complex64, n int)
TEXT ·magnitudeNEON(SB), NOSPLIT, $0-24
	MOVD dst+0(FP), R0
	MOVD x+8(FP), R1
	MOVD n+16(FP), R2
	CBZ  R2, done

loop:
	VLD2.P 32(R1), [V0.S4, V1.S4]
	FMUL4S(2, 0, 0)
	FMUL4S(3, 1, 1)
	FADD4S(2, 2, 3)
	FSQRT4S(2, 2)
	VST1.P [V2.S4], 16(R0)
	SUBS   $4, R2, R2
	BNE    loop

done:
	RET

// ------------------------------------------------------------------ DotRC

// func dotRCNEON(taps *float32, x *complex64, n int) (re, im float32)
// Sixteen taps per iteration into four accumulator pairs (V16..V23), then
// blocks of four into the first pair; n is a multiple of 4.
TEXT ·dotRCNEON(SB), NOSPLIT, $0-32
	MOVD taps+0(FP), R0
	MOVD x+8(FP), R1
	MOVD n+16(FP), R2
	VEOR V16.B16, V16.B16, V16.B16
	VEOR V17.B16, V17.B16, V17.B16
	VEOR V18.B16, V18.B16, V18.B16
	VEOR V19.B16, V19.B16, V19.B16
	VEOR V20.B16, V20.B16, V20.B16
	VEOR V21.B16, V21.B16, V21.B16
	VEOR V22.B16, V22.B16, V22.B16
	VEOR V23.B16, V23.B16, V23.B16
	CMP  $16, R2
	BLT  tail

loop:
	VLD1.P 64(R0), [V0.S4, V1.S4, V2.S4, V3.S4] // h0..h15
	VLD2.P 32(R1), [V4.S4, V5.S4]
	VLD2.P 32(R1), [V6.S4, V7.S4]
	VLD2.P 32(R1), [V24.S4, V25.S4]
	VLD2.P 32(R1), [V26.S4, V27.S4]
	FMLA4S(16, 0, 4)
	FMLA4S(17, 0, 5)
	FMLA4S(18, 1, 6)
	FMLA4S(19, 1, 7)
	FMLA4S(20, 2, 24)
	FMLA4S(21, 2, 25)
	FMLA4S(22, 3, 26)
	FMLA4S(23, 3, 27)
	SUB  $16, R2, R2
	CMP  $16, R2
	BGE  loop

tail:
	CBZ R2, reduce

tail4:
	VLD1.P 16(R0), [V0.S4]
	VLD2.P 32(R1), [V4.S4, V5.S4]
	FMLA4S(16, 0, 4)
	FMLA4S(17, 0, 5)
	SUBS   $4, R2, R2
	BNE    tail4

reduce:
	FADD4S(16, 16, 18)
	FADD4S(20, 20, 22)
	FADD4S(16, 16, 20) // re in four lanes
	FADD4S(17, 17, 19)
	FADD4S(21, 21, 23)
	FADD4S(17, 17, 21) // im in four lanes
	FADDP4S(16, 16, 17) // re01 re23 im01 im23
	FADDP4S(16, 16, 16) // re im re im
	FMOVS F16, re+24(FP)
	VDUP  V16.S[1], V17.S4
	FMOVS F17, im+28(FP)
	RET

// func dotRRNEON(taps, x *float32, n int) float32
// n a multiple of 4, at least 4.
TEXT ·dotRRNEON(SB), NOSPLIT, $0-28
	MOVD taps+0(FP), R0
	MOVD x+8(FP), R1
	MOVD n+16(FP), R2
	VEOR V16.B16, V16.B16, V16.B16
	VEOR V17.B16, V17.B16, V17.B16
	VEOR V18.B16, V18.B16, V18.B16
	VEOR V19.B16, V19.B16, V19.B16
	CMP  $16, R2
	BLT  rrtail

rrloop:
	VLD1.P 64(R0), [V0.S4, V1.S4, V2.S4, V3.S4]
	VLD1.P 64(R1), [V4.S4, V5.S4, V6.S4, V7.S4]
	FMLA4S(16, 0, 4)
	FMLA4S(17, 1, 5)
	FMLA4S(18, 2, 6)
	FMLA4S(19, 3, 7)
	SUB  $16, R2, R2
	CMP  $16, R2
	BGE  rrloop

rrtail:
	CBZ R2, rrreduce

rrtail4:
	VLD1.P 16(R0), [V0.S4]
	VLD1.P 16(R1), [V4.S4]
	FMLA4S(16, 0, 4)
	SUBS   $4, R2, R2
	BNE    rrtail4

rrreduce:
	FADD4S(16, 16, 17)
	FADD4S(18, 18, 19)
	FADD4S(16, 16, 18)
	FADDP4S(16, 16, 16) // s01 s23 s01 s23
	FADDP2S(16, 16)     // s0123
	FMOVS F16, ret+24(FP)
	RET

// func firRRStepNEON(dst, taps, x *float32, n, w, step int)
// n ≥ 1; w a multiple of 4, ≥ 4; step ≥ 1. Each output: the sums of
// dotRRNEON in the same order.
TEXT ·firRRStepNEON(SB), NOSPLIT, $0-48
	MOVD dst+0(FP), R0
	MOVD taps+8(FP), R1
	MOVD x+16(FP), R2
	MOVD n+24(FP), R3
	MOVD w+32(FP), R4
	MOVD step+40(FP), R5
	LSL  $2, R5, R5

stouter:
	MOVD R1, R6
	MOVD R2, R7
	MOVD R4, R8
	VEOR V16.B16, V16.B16, V16.B16
	VEOR V17.B16, V17.B16, V17.B16
	VEOR V18.B16, V18.B16, V18.B16
	VEOR V19.B16, V19.B16, V19.B16
	CMP  $16, R8
	BLT  sttail

stloop:
	VLD1.P 64(R6), [V0.S4, V1.S4, V2.S4, V3.S4]
	VLD1.P 64(R7), [V4.S4, V5.S4, V6.S4, V7.S4]
	FMLA4S(16, 0, 4)
	FMLA4S(17, 1, 5)
	FMLA4S(18, 2, 6)
	FMLA4S(19, 3, 7)
	SUB  $16, R8, R8
	CMP  $16, R8
	BGE  stloop

sttail:
	CBZ R8, streduce

sttail4:
	VLD1.P 16(R6), [V0.S4]
	VLD1.P 16(R7), [V4.S4]
	FMLA4S(16, 0, 4)
	SUBS   $4, R8, R8
	BNE    sttail4

streduce:
	FADD4S(16, 16, 17)
	FADD4S(18, 18, 19)
	FADD4S(16, 16, 18)
	FADDP4S(16, 16, 16)
	FADDP2S(16, 16)
	FMOVS F16, (R0)
	ADD   $4, R0, R0
	ADD   R5, R2, R2
	SUBS  $1, R3, R3
	BNE   stouter
	RET

// func nlms16NEON(w *[16]float32, line, x, y *float32, n int, k *[4]float32)
// n ≥ 1; k = [mu, 16, eps, 0]. w lives in V0-V3 for the whole call; the
// window u = line[i:i+16] in V4-V7.
TEXT ·nlms16NEON(SB), NOSPLIT, $0-48
	MOVD w+0(FP), R0
	MOVD line+8(FP), R1
	MOVD x+16(FP), R2
	MOVD y+24(FP), R3
	MOVD n+32(FP), R4
	MOVD k+40(FP), R5
	VLD1 (R0), [V0.S4, V1.S4, V2.S4, V3.S4]
	FMOVS 0(R5), F24 // mu
	FMOVS 4(R5), F25 // 16
	FMOVS 8(R5), F26 // eps

nlloop:
	VLD1 (R1), [V4.S4, V5.S4, V6.S4, V7.S4]
	ADD  $4, R1, R1
	FMUL4S(16, 0, 4)
	FMUL4S(17, 1, 5)
	FMUL4S(18, 4, 4)
	FMUL4S(19, 5, 5)
	FMLA4S(16, 2, 6)
	FMLA4S(17, 3, 7)
	FMLA4S(18, 6, 6)
	FMLA4S(19, 7, 7)
	FADD4S(16, 16, 17)
	FADD4S(18, 18, 19)
	FADDP4S(16, 16, 18) // y01 y23 e01 e23
	FADDP4S(16, 16, 16) // y en y en
	FMOVS (R2), F20     // v
	ADD   $4, R2, R2
	VDUP  V16.S[1], V17.S4
	FMOVS F16, (R3)
	ADD   $4, R3, R3
	FSUBS F16, F20, F21 // e = v - y
	FMULS F20, F20, F22 // v*v
	FMULS F25, F22, F22 // 16*v*v
	FADDS F22, F17, F22 // en + 16*v*v
	FADDS F26, F22, F22 // + eps
	FMULS F24, F21, F21 // mu*e
	FDIVS F22, F21, F23 // g
	FMLAE(0, 4, 23, 0)
	FMLAE(1, 5, 23, 0)
	FMLAE(2, 6, 23, 0)
	FMLAE(3, 7, 23, 0)
	SUBS  $1, R4, R4
	BNE   nlloop
	VST1  [V0.S4, V1.S4, V2.S4, V3.S4], (R0)
	RET

// ------------------------------------------------------------------ CU8, CS16

// 127.5f and 1/127.5f.
DATA cu8Const<>+0x00(SB)/4, $0x42ff0000
DATA cu8Const<>+0x04(SB)/4, $0x3c008081
GLOBL cu8Const<>(SB), RODATA|NOPTR, $8

// func cu8NEON(dst *complex64, src *byte, n int)
// Eight samples (16 bytes) per step: widen u8 → u16 → u32, convert, k = x − 127.5
// (exact), then k/127.5 correctly rounded without a divide: q = k·r,
// e = k − q·127.5 (exact with FMLS), q += e·r. Checked equal to the generic
// table for all 256 bytes (TestCU8_BitIdentical).
TEXT ·cu8NEON(SB), NOSPLIT, $0-24
	MOVD dst+0(FP), R0
	MOVD src+8(FP), R1
	MOVD n+16(FP), R2
	CBZ  R2, done
	MOVD $cu8Const<>(SB), R3
	VLD1 (R3), [V30.S2] // V30.S[0] = 127.5, V30.S[1] = 1/127.5
	VDUP V30.S[0], V29.S4

loop:
	VLD1.P 16(R1), [V0.B16]
	VUXTL  V0.B8, V1.H8
	VUXTL2 V0.B16, V2.H8
	VUXTL  V1.H4, V3.S4
	VUXTL2 V1.H8, V4.S4
	VUXTL  V2.H4, V5.S4
	VUXTL2 V2.H8, V6.S4
	UCVTF4S(3, 3)
	UCVTF4S(4, 4)
	UCVTF4S(5, 5)
	UCVTF4S(6, 6)
	FSUB4S(3, 3, 29)     // k
	FSUB4S(4, 4, 29)
	FSUB4S(5, 5, 29)
	FSUB4S(6, 6, 29)
	FMULE(16, 3, 30, 1)  // q = k·r
	FMULE(17, 4, 30, 1)
	FMULE(18, 5, 30, 1)
	FMULE(19, 6, 30, 1)
	FMLSE(3, 16, 30, 0)  // e = k − q·127.5
	FMLSE(4, 17, 30, 0)
	FMLSE(5, 18, 30, 0)
	FMLSE(6, 19, 30, 0)
	FMLAE(16, 3, 30, 1)  // q += e·r
	FMLAE(17, 4, 30, 1)
	FMLAE(18, 5, 30, 1)
	FMLAE(19, 6, 30, 1)
	VST1.P [V16.S4, V17.S4, V18.S4, V19.S4], 64(R0)
	SUBS   $8, R2, R2
	BNE    loop

done:
	RET

// func cs16NEON(dst *complex64, src *byte, n int)
// Eight samples (32 bytes) per step: sign-extend to 32 bits and convert as
// Q15 fixed point (x·2^−15 in one exact instruction).
TEXT ·cs16NEON(SB), NOSPLIT, $0-24
	MOVD dst+0(FP), R0
	MOVD src+8(FP), R1
	MOVD n+16(FP), R2
	CBZ  R2, done

loop:
	VLD1.P 32(R1), [V0.H8, V1.H8]
	SXTL4S(2, 0)
	SXTL24S(3, 0)
	SXTL4S(4, 1)
	SXTL24S(5, 1)
	SCVTF4SQ15(2, 2)
	SCVTF4SQ15(3, 3)
	SCVTF4SQ15(4, 4)
	SCVTF4SQ15(5, 5)
	VST1.P [V2.S4, V3.S4, V4.S4, V5.S4], 64(R0)
	SUBS   $8, R2, R2
	BNE    loop

done:
	RET

// func cu8AffineNEON(dst *complex64, src *byte, n int, k *[8]float32, acc *[20]float32)
// Sixteen samples per step: VLD2 splits the bytes into I and Q, widen u8 → u32,
// convert (exact), moments by lane (exact integers, see the Go declaration),
// then re = bI + aI·u_I, im = bQ + aQ·u_Q + cI·u_I and VST2 interleaves them.
// V30 = [aI bI aQ cI], V24/V25 = bI/bQ in every lane, V20–V23, V26 = moments.
TEXT ·cu8AffineNEON(SB), NOSPLIT, $0-40
	MOVD dst+0(FP), R0
	MOVD src+8(FP), R1
	MOVD n+16(FP), R2
	MOVD k+24(FP), R3
	MOVD acc+32(FP), R4
	VLD1 (R3), [V30.S4, V31.S4]
	VDUP V30.S[1], V24.S4
	VDUP V31.S[0], V25.S4
	VEOR V20.B16, V20.B16, V20.B16
	VEOR V21.B16, V21.B16, V21.B16
	VEOR V22.B16, V22.B16, V22.B16
	VEOR V23.B16, V23.B16, V23.B16
	VEOR V26.B16, V26.B16, V26.B16
	CBZ  R2, affdone

affloop:
	VLD2.P 32(R1), [V0.B16, V1.B16]
	VUXTL  V0.B8, V2.H8
	VUXTL2 V0.B16, V3.H8
	VUXTL  V2.H4, V4.S4
	VUXTL2 V2.H8, V5.S4
	VUXTL  V3.H4, V6.S4
	VUXTL2 V3.H8, V7.S4
	VUXTL  V1.B8, V2.H8
	VUXTL2 V1.B16, V3.H8
	VUXTL  V2.H4, V8.S4
	VUXTL2 V2.H8, V9.S4
	VUXTL  V3.H4, V10.S4
	VUXTL2 V3.H8, V11.S4
	UCVTF4S(4, 4)
	UCVTF4S(5, 5)
	UCVTF4S(6, 6)
	UCVTF4S(7, 7)
	UCVTF4S(8, 8)
	UCVTF4S(9, 9)
	UCVTF4S(10, 10)
	UCVTF4S(11, 11)
	FADD4S(20, 20, 4)
	FADD4S(21, 21, 8)
	FMLA4S(22, 4, 4)
	FMLA4S(23, 8, 8)
	FMLA4S(26, 4, 8)
	FADD4S(20, 20, 5)
	FADD4S(21, 21, 9)
	FMLA4S(22, 5, 5)
	FMLA4S(23, 9, 9)
	FMLA4S(26, 5, 9)
	FADD4S(20, 20, 6)
	FADD4S(21, 21, 10)
	FMLA4S(22, 6, 6)
	FMLA4S(23, 10, 10)
	FMLA4S(26, 6, 10)
	FADD4S(20, 20, 7)
	FADD4S(21, 21, 11)
	FMLA4S(22, 7, 7)
	FMLA4S(23, 11, 11)
	FMLA4S(26, 7, 11)
	VORR V24.B16, V24.B16, V12.B16
	VORR V25.B16, V25.B16, V13.B16
	VORR V24.B16, V24.B16, V14.B16
	VORR V25.B16, V25.B16, V15.B16
	VORR V24.B16, V24.B16, V16.B16
	VORR V25.B16, V25.B16, V17.B16
	VORR V24.B16, V24.B16, V18.B16
	VORR V25.B16, V25.B16, V19.B16
	FMLAE(12, 4, 30, 0)  // re = bI + aI·u_I
	FMLAE(13, 8, 30, 2)  // im = bQ + aQ·u_Q
	FMLAE(14, 5, 30, 0)
	FMLAE(15, 9, 30, 2)
	FMLAE(16, 6, 30, 0)
	FMLAE(17, 10, 30, 2)
	FMLAE(18, 7, 30, 0)
	FMLAE(19, 11, 30, 2)
	FMLAE(13, 4, 30, 3)  // im += cI·u_I
	FMLAE(15, 5, 30, 3)
	FMLAE(17, 6, 30, 3)
	FMLAE(19, 7, 30, 3)
	VST2.P [V12.S4, V13.S4], 32(R0)
	VST2.P [V14.S4, V15.S4], 32(R0)
	VST2.P [V16.S4, V17.S4], 32(R0)
	VST2.P [V18.S4, V19.S4], 32(R0)
	SUBS   $16, R2, R2
	BNE    affloop

affdone:
	VST1.P [V20.S4, V21.S4, V22.S4, V23.S4], 64(R4)
	VST1   [V26.S4], (R4)
	RET

// func firRCNEON(dst *complex64, taps *float32, x *complex64, n, w int)
// Eight outputs per outer pass: for each tap t_k (replicated by VLD1R into
// all four lanes) the interleaved samples x[j+k..j+k+7] (one four-register
// VLD1, re and im alike: the taps are real) times t_k into four accumulators;
// even and odd taps feed separate sets (V16–V19, V20–V23) so the multiply-adds
// of consecutive taps do not wait on each other. dst[j] = Σ_k t_k·x[j+k].
// fmla/fadd Vd.2S, Vn.2S, Vm.2S: one complex sample (firRC1NEON).
#define FMLA2S(d, n, m) WORD $(0x0E20CC00 | ((m)<<16) | ((n)<<5) | (d))
#define FADD2S(d, n, m) WORD $(0x0E20D400 | ((m)<<16) | ((n)<<5) | (d))

// firRC1NEON computes n outputs one at a time with exactly the operations a
// lane pair of firRCNEON applies (even taps then a last odd tap into one
// fused sum, odd taps into another, added at the end), so an output is the
// same bits whichever kernel computed it.
TEXT ·firRC1NEON(SB), NOSPLIT, $0-40
	MOVD dst+0(FP), R0
	MOVD taps+8(FP), R2
	MOVD x+16(FP), R1
	MOVD n+24(FP), R3
	MOVD w+32(FP), R4
	CBZ  R3, fir1done
	LSR  $1, R4, R9
	AND  $1, R4, R10

fir1outer:
	VEOR V16.B16, V16.B16, V16.B16
	VEOR V20.B16, V20.B16, V20.B16
	MOVD R1, R5
	MOVD R2, R6
	MOVD R9, R7
	CBZ  R7, fir1odd

fir1pair:
	VLD1R.P 4(R6), [V8.S4]
	VLD1R.P 4(R6), [V9.S4]
	VLD1.P  8(R5), [V0.S2]
	VLD1.P  8(R5), [V1.S2]
	FMLA2S(16, 0, 8)
	FMLA2S(20, 1, 9)
	SUBS    $1, R7, R7
	BNE     fir1pair

fir1odd:
	CBZ    R10, fir1store
	VLD1R  (R6), [V8.S4]
	VLD1   (R5), [V0.S2]
	FMLA2S(16, 0, 8)

fir1store:
	FADD2S(16, 16, 20)
	VST1.P [V16.S2], 8(R0)
	ADD    $8, R1, R1
	SUBS   $1, R3, R3
	BNE    fir1outer

fir1done:
	RET

// FIRPAIR: one tap pair on eight outputs: even tap V8 times the even window
// (e0..e3 = x[j+k..j+k+7]) into V16..V19, odd tap V9 times the odd window
// (o0..o3 = x[j+k+1..j+k+8]) into V20..V23. e3/o3 last: they may be the
// registers just loaded.
#define FIRPAIR(e0, e1, e2, e3, o0, o1, o2, o3) \
	FMLA4S(16, e0, 8) \
	FMLA4S(20, o0, 9) \
	FMLA4S(17, e1, 8) \
	FMLA4S(21, o1, 9) \
	FMLA4S(18, e2, 8) \
	FMLA4S(22, o2, 9) \
	FMLA4S(19, e3, 8) \
	FMLA4S(23, o3, 9)

// FIRNEXT loads the next tap pair and the one new register of each sliding
// window (the even window moves by two samples per pair: one register).
#define FIRNEXT(ve, vo) \
	VLD1.P 16(R5), [ve.S4] \
	VLD1.P 16(R11), [vo.S4] \
	VLD1R.P 4(R6), [V8.S4] \
	VLD1R.P 4(R6), [V9.S4]

// firRCNEON: eight outputs at a time. The windows of x slide along the taps:
// after the first pair each pair loads one register per window instead of
// the whole eight samples (the loads, not the multiplies, bounded the old
// form on a Cortex-A53). Each accumulator gets its taps in the same order
// as before (even taps then a last odd tap into V16..V19, odd taps into
// V20..V23, summed at the end).
TEXT ·firRCNEON(SB), NOSPLIT, $0-40
	MOVD dst+0(FP), R0
	MOVD taps+8(FP), R2
	MOVD x+16(FP), R1
	MOVD n+24(FP), R3
	MOVD w+32(FP), R4
	CBZ  R3, firdone
	LSR  $1, R4, R9          // tap pairs
	AND  $1, R4, R10         // one more tap when w is odd

firouter:
	VEOR V16.B16, V16.B16, V16.B16
	VEOR V17.B16, V17.B16, V17.B16
	VEOR V18.B16, V18.B16, V18.B16
	VEOR V19.B16, V19.B16, V19.B16
	VEOR V20.B16, V20.B16, V20.B16
	VEOR V21.B16, V21.B16, V21.B16
	VEOR V22.B16, V22.B16, V22.B16
	VEOR V23.B16, V23.B16, V23.B16
	MOVD R2, R6              // t_k
	CBZ  R9, firodd
	VLD1 (R1), [V0.S4, V1.S4, V2.S4, V3.S4] // even window x[j..j+7]
	ADD  $8, R1, R11
	VLD1 (R11), [V4.S4, V5.S4, V6.S4, V7.S4] // odd window x[j+1..j+8]
	ADD  $64, R1, R5         // next even register: x[j+8]
	ADD  $64, R11, R11       // next odd register: x[j+9]
	VLD1R.P 4(R6), [V8.S4]
	VLD1R.P 4(R6), [V9.S4]
	FIRPAIR(0, 1, 2, 3, 4, 5, 6, 7)
	SUB  $1, R9, R7

firpairs:
	CBZ  R7, firodd
	FIRNEXT(V0, V4)
	FIRPAIR(1, 2, 3, 0, 5, 6, 7, 4)
	SUBS $1, R7, R7
	BEQ  firodd
	FIRNEXT(V1, V5)
	FIRPAIR(2, 3, 0, 1, 6, 7, 4, 5)
	SUBS $1, R7, R7
	BEQ  firodd
	FIRNEXT(V2, V6)
	FIRPAIR(3, 0, 1, 2, 7, 4, 5, 6)
	SUBS $1, R7, R7
	BEQ  firodd
	FIRNEXT(V3, V7)
	FIRPAIR(0, 1, 2, 3, 4, 5, 6, 7)
	SUB  $1, R7, R7
	B    firpairs

firodd:
	CBZ    R10, firstore
	ADD    R9<<4, R1, R12    // x[j+w−1]: two samples per pair
	VLD1R  (R6), [V8.S4]
	VLD1   (R12), [V24.S4, V25.S4, V26.S4, V27.S4]
	FMLA4S(16, 24, 8)
	FMLA4S(17, 25, 8)
	FMLA4S(18, 26, 8)
	FMLA4S(19, 27, 8)

firstore:
	FADD4S(16, 16, 20)
	FADD4S(17, 17, 21)
	FADD4S(18, 18, 22)
	FADD4S(19, 19, 23)
	VST1.P [V16.S4, V17.S4, V18.S4, V19.S4], 64(R0)
	ADD    $64, R1, R1
	SUBS   $8, R3, R3
	BNE    firouter

firdone:
	RET

// HSTEP: (br, bi) = (br, bi) + (ar, ai)·(wr, wi), the loaded column plus the
// accumulator times w, four bins (re and im deinterleaved).
#define HSTEP(br, bi, ar, ai, wr, wi) \
	FMLA4S(br, ar, wr) \
	FMLS4S(br, ai, wi) \
	FMLA4S(bi, ar, wi) \
	FMLA4S(bi, ai, wr)

// func hornerNEON(dst, z *complex64, n, stride, cols int, w, h *complex64)
// Eight bins per pass, two groups of four (independent chains). The
// accumulator starts as the last column and alternates between two register
// sets, A (V16–V19) and B (V0–V3): each step loads the next column into the
// free set and adds the other one times w into it. cols−1 steps: (cols−2)/2
// pairs and a last step into B, then × h. Each column read is a new cache
// line in another 8 KiB stripe — more streams than the hardware prefetcher
// follows — so every load also prefetches its line two passes ahead.
TEXT ·hornerNEON(SB), NOSPLIT, $0-56
	MOVD dst+0(FP), R0
	MOVD z+8(FP), R1
	MOVD n+16(FP), R2
	MOVD stride+24(FP), R3
	MOVD cols+32(FP), R4
	MOVD w+40(FP), R5
	MOVD h+48(FP), R6
	CBZ  R2, hdone
	LSL  $3, R3, R3          // stride in bytes
	SUB  $1, R4, R7
	MUL  R3, R7, R7          // offset of the last column
	SUB  $2, R4, R8
	LSR  $1, R8, R8          // step pairs

hloop:
	VLD2.P 32(R5), [V20.S4, V21.S4]
	VLD2.P 32(R5), [V22.S4, V23.S4]
	ADD    R7, R1, R9
	ADD    $32, R9, R10
	VLD2   (R9), [V16.S4, V17.S4]
	VLD2   (R10), [V18.S4, V19.S4]
	PRFM   128(R9), PLDL1KEEP
	MOVD   R8, R11
	CBZ    R11, hlast

hpair:
	SUB    R3, R9, R9
	ADD    $32, R9, R10
	VLD2   (R9), [V0.S4, V1.S4]
	VLD2   (R10), [V2.S4, V3.S4]
	PRFM   128(R9), PLDL1KEEP
	HSTEP(0, 1, 16, 17, 20, 21)
	HSTEP(2, 3, 18, 19, 22, 23)
	SUB    R3, R9, R9
	ADD    $32, R9, R10
	VLD2   (R9), [V16.S4, V17.S4]
	VLD2   (R10), [V18.S4, V19.S4]
	PRFM   128(R9), PLDL1KEEP
	HSTEP(16, 17, 0, 1, 20, 21)
	HSTEP(18, 19, 2, 3, 22, 23)
	SUBS   $1, R11, R11
	BNE    hpair

hlast:
	SUB    R3, R9, R9
	ADD    $32, R9, R10
	VLD2   (R9), [V0.S4, V1.S4]
	VLD2   (R10), [V2.S4, V3.S4]
	PRFM   128(R9), PLDL1KEEP
	HSTEP(0, 1, 16, 17, 20, 21)
	HSTEP(2, 3, 18, 19, 22, 23)
	VLD2.P 32(R6), [V4.S4, V5.S4]
	VLD2.P 32(R6), [V6.S4, V7.S4]
	FMUL4S(24, 0, 4)
	FMLS4S(24, 1, 5)
	FMUL4S(25, 0, 5)
	FMLA4S(25, 1, 4)
	FMUL4S(26, 2, 6)
	FMLS4S(26, 3, 7)
	FMUL4S(27, 2, 7)
	FMLA4S(27, 3, 6)
	VST2.P [V24.S4, V25.S4], 32(R0)
	VST2.P [V26.S4, V27.S4], 32(R0)
	ADD    $64, R1, R1
	SUBS   $8, R2, R2
	BNE    hloop

hdone:
	RET

// ---------------------------------------------- Converted into columns, Horner by 16
// (cu8AffineColsNEON, hornerNEON2.)
// ZIP1 Vd.16B, Vn.16B, Vm.16B   (d = n0,m0,n1,m1,...,n7,m7)
#define ZIP1_16B(d, n, m) WORD $(0x4E003800 | ((m)<<16) | ((n)<<5) | (d))
// ZIP2 Vd.16B, Vn.16B, Vm.16B   (d = n8,m8,...,n15,m15)
#define ZIP2_16B(d, n, m) WORD $(0x4E007800 | ((m)<<16) | ((n)<<5) | (d))
// UMULL Vd.8H, Vn.8B, Vm.8B     (low 8 bytes, u8*u8 -> u16)
#define UMULL_8H(d, n, m) WORD $(0x2E20C000 | ((m)<<16) | ((n)<<5) | (d))
// UMULL2 Vd.8H, Vn.16B, Vm.16B  (high 8 bytes)
#define UMULL2_8H(d, n, m) WORD $(0x6E20C000 | ((m)<<16) | ((n)<<5) | (d))
// UADALP Vd.8H, Vn.16B          (d.u16[j] += n.u8[2j] + n.u8[2j+1])
#define UADALP_8H(d, n) WORD $(0x6E206800 | ((n)<<5) | (d))
// UADALP Vd.4S, Vn.8H           (d.u32[j] += n.u16[2j] + n.u16[2j+1])
#define UADALP_4S(d, n) WORD $(0x6E606800 | ((n)<<5) | (d))
// UXTL Vd.8H, Vn.8B  /  UXTL2 Vd.8H, Vn.16B   (USHLL/USHLL2 #0)
#define UXTL_8H(d, n) WORD $(0x2F08A400 | ((n)<<5) | (d))
#define UXTL2_8H(d, n) WORD $(0x6F08A400 | ((n)<<5) | (d))
// UXTL Vd.4S, Vn.4H  /  UXTL2 Vd.4S, Vn.8H
#define UXTL_4S(d, n) WORD $(0x2F10A400 | ((n)<<5) | (d))
#define UXTL2_4S(d, n) WORD $(0x6F10A400 | ((n)<<5) | (d))
// MOV Vd.16B, Vn.16B            (ORR Vd.16B, Vn.16B, Vn.16B)
#define MOV_16B(d, n) WORD $(0x4EA01C00 | ((n)<<16) | ((n)<<5) | (d))
// ADD Vd.4S, Vn.4S, Vm.4S       (integer)
#define ADDI_4S(d, n, m) WORD $(0x4EA08400 | ((m)<<16) | ((n)<<5) | (d))

// One group of 4 columns x 4 rows. ti/tq = registers holding the 16 I / 16 Q
// bytes already transposed (bytes 4c..4c+3 = rows 0..3 of column c of the group).
// Integer moments into V20 (sum I, u16 lanes), V21 (sum Q, u16), V22 (I*I, u32),
// V23 (Q*Q, u32), V26 (I*Q, u32). Results: column c -> re/im in
// (V16,V17) (V18,V19) (V27,V28) (V29,V31), lanes = rows.
// Constants: V30 = [aI,bI,aQ,cI], V24 = dup bI, V25 = dup bQ.
#define CU8GRP(ti, tq) \
	UMULL_8H(16, ti, ti) \
	UMULL2_8H(17, ti, ti) \
	UMULL_8H(18, tq, tq) \
	UMULL2_8H(19, tq, tq) \
	UMULL_8H(27, ti, tq) \
	UMULL2_8H(28, ti, tq) \
	UADALP_8H(20, ti) \
	UADALP_8H(21, tq) \
	UXTL_8H(8, ti) \
	UXTL2_8H(10, ti) \
	UXTL_8H(12, tq) \
	UXTL2_8H(14, tq) \
	UADALP_4S(22, 16) \
	UADALP_4S(23, 18) \
	UADALP_4S(26, 27) \
	UXTL2_4S(9, 8) \
	UXTL_4S(8, 8) \
	UXTL2_4S(11, 10) \
	UXTL_4S(10, 10) \
	UADALP_4S(22, 17) \
	UADALP_4S(23, 19) \
	UADALP_4S(26, 28) \
	UXTL2_4S(13, 12) \
	UXTL_4S(12, 12) \
	UXTL2_4S(15, 14) \
	UXTL_4S(14, 14) \
	UCVTF4S(8, 8) \
	UCVTF4S(12, 12) \
	UCVTF4S(9, 9) \
	UCVTF4S(13, 13) \
	UCVTF4S(10, 10) \
	UCVTF4S(14, 14) \
	UCVTF4S(11, 11) \
	UCVTF4S(15, 15) \
	MOV_16B(16, 24) \
	MOV_16B(17, 25) \
	MOV_16B(18, 24) \
	MOV_16B(19, 25) \
	MOV_16B(27, 24) \
	MOV_16B(28, 25) \
	FMLAE(16, 8, 30, 0) \
	FMLAE(17, 12, 30, 2) \
	FMLAE(18, 9, 30, 0) \
	FMLAE(19, 13, 30, 2) \
	MOV_16B(12, 24) \
	MOV_16B(13, 25) \
	FMLAE(27, 10, 30, 0) \
	FMLAE(28, 14, 30, 2) \
	FMLAE(12, 11, 30, 0) \
	FMLAE(13, 15, 30, 2) \
	FMLAE(17, 8, 30, 3) \
	FMLAE(19, 9, 30, 3) \
	FMLAE(28, 10, 30, 3) \
	FMLAE(13, 11, 30, 3)

// func cu8AffineColsNEON(cols *complex64, src *byte, quads, stride int, k *[8]float32, acc *[20]float32)
// Requires 1 <= quads <= 16 (0 is tolerated: only acc is written, as zeros).
TEXT ·cu8AffineColsNEON(SB), NOSPLIT, $0-48
	MOVD cols+0(FP), R0
	MOVD src+8(FP), R1
	MOVD quads+16(FP), R2
	MOVD stride+24(FP), R3
	MOVD k+32(FP), R5
	MOVD acc+40(FP), R4
	VLD1 (R5), [V30.S4, V31.S4]
	VDUP V30.S[1], V24.S4
	VDUP V31.S[0], V25.S4
	VEOR V20.B16, V20.B16, V20.B16
	VEOR V21.B16, V21.B16, V21.B16
	VEOR V22.B16, V22.B16, V22.B16
	VEOR V23.B16, V23.B16, V23.B16
	VEOR V26.B16, V26.B16, V26.B16
	LSL  $3, R3, R3
	CBZ  R2, cu8cdone

cu8cloop:
	// four rows of 16 samples: I in V0,V2,V4,V6 ; Q in V1,V3,V5,V7
	VLD2.P 32(R1), [V0.B16, V1.B16]
	VLD2.P 32(R1), [V2.B16, V3.B16]
	VLD2.P 32(R1), [V4.B16, V5.B16]
	VLD2.P 32(R1), [V6.B16, V7.B16]
	PRFM 128(R1), PLDL1KEEP
	PRFM 192(R1), PLDL1KEEP
	// byte-domain 4x16 transpose: afterwards V0,V2,V4,V6 (I) and V1,V3,V5,V7 (Q)
	// hold columns 0-3, 4-7, 8-11, 12-15, each as 4 bytes = rows 0..3.
	ZIP1_16B(8, 0, 4)
	ZIP2_16B(9, 0, 4)
	ZIP1_16B(10, 2, 6)
	ZIP2_16B(11, 2, 6)
	ZIP1_16B(12, 1, 5)
	ZIP2_16B(13, 1, 5)
	ZIP1_16B(14, 3, 7)
	ZIP2_16B(15, 3, 7)
	ZIP1_16B(0, 8, 10)
	ZIP2_16B(2, 8, 10)
	ZIP1_16B(4, 9, 11)
	ZIP2_16B(6, 9, 11)
	ZIP1_16B(1, 12, 14)
	ZIP2_16B(3, 12, 14)
	ZIP1_16B(5, 13, 15)
	ZIP2_16B(7, 13, 15)
	MOVD R0, R9

	CU8GRP(0, 1)
	VST2 [V16.S4, V17.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V18.S4, V19.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V27.S4, V28.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V12.S4, V13.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9

	CU8GRP(2, 3)
	VST2 [V16.S4, V17.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V18.S4, V19.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V27.S4, V28.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V12.S4, V13.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9

	CU8GRP(4, 5)
	VST2 [V16.S4, V17.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V18.S4, V19.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V27.S4, V28.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V12.S4, V13.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9

	CU8GRP(6, 7)
	VST2 [V16.S4, V17.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V18.S4, V19.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V27.S4, V28.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V12.S4, V13.S4], (R9)
	PRFM 64(R9), PLDL1KEEP

	ADD  $32, R0, R0
	SUBS $1, R2, R2
	BNE  cu8cloop

cu8cdone:
	// u16 sums -> u32 lanes, then everything to float32 (all values < 2^24: exact)
	UXTL_4S(0, 20)
	UXTL2_4S(1, 20)
	UXTL_4S(2, 21)
	UXTL2_4S(3, 21)
	ADDI_4S(0, 0, 1)
	ADDI_4S(1, 2, 3)
	UCVTF4S(0, 0)
	UCVTF4S(1, 1)
	UCVTF4S(2, 22)
	UCVTF4S(3, 23)
	UCVTF4S(4, 26)
	VST1.P [V0.S4, V1.S4, V2.S4, V3.S4], 64(R4)
	VST1 [V4.S4], (R4)
	RET

// Horner step, 16 bins (4 groups of 4). Target set base b, source set base a
// (re = base+2g, im = base+2g+1), w in V16..V23 (re = 16+2g, im = 17+2g).
// Front half: the two products that use the source real part.
#define HN2FRONT(b, a) \
	FMLA4S((b)+0, (a)+0, 16) \
	FMLA4S((b)+2, (a)+2, 18) \
	FMLA4S((b)+4, (a)+4, 20) \
	FMLA4S((b)+6, (a)+6, 22) \
	FMLA4S((b)+1, (a)+0, 17) \
	FMLA4S((b)+3, (a)+2, 19) \
	FMLA4S((b)+5, (a)+4, 21) \
	FMLA4S((b)+7, (a)+6, 23)

// Back half for one group: the two products that use the source imaginary part.
#define HN2BACK(br, bi, ai, wr, wi) \
	FMLS4S(br, ai, wi) \
	FMLA4S(bi, ai, wr)

// func hornerNEON2(dst, z *complex64, n, stride, cols int, w, h *complex64)
// n must be a multiple of 16; cols even and >= 2.
TEXT ·hornerNEON2(SB), NOSPLIT, $0-56
	MOVD dst+0(FP), R0
	MOVD z+8(FP), R1
	MOVD n+16(FP), R2
	MOVD stride+24(FP), R3
	MOVD cols+32(FP), R4
	MOVD w+40(FP), R5
	MOVD h+48(FP), R6
	CBZ  R2, hn2done
	LSL  $3, R3, R3
	SUB  $1, R4, R7
	MUL  R3, R7, R7              // byte offset of the last column
	SUB  $2, R4, R8
	LSR  $1, R8, R8              // (cols-2)/2 double steps
	ADD  $96, R3, R12            // column step back, undoing three post-increments

hn2loop:
	// w -> V16..V23, h -> V24..V31 (loaded early: no load-use stall at the end)
	VLD2.P 32(R5), [V16.S4, V17.S4]
	VLD2.P 32(R5), [V18.S4, V19.S4]
	VLD2.P 32(R5), [V20.S4, V21.S4]
	VLD2.P 32(R5), [V22.S4, V23.S4]
	VLD2.P 32(R6), [V24.S4, V25.S4]
	VLD2.P 32(R6), [V26.S4, V27.S4]
	VLD2.P 32(R6), [V28.S4, V29.S4]
	VLD2.P 32(R6), [V30.S4, V31.S4]
	PRFM 64(R5), PLDL1KEEP
	PRFM 128(R5), PLDL1KEEP
	PRFM 64(R6), PLDL1KEEP
	PRFM 128(R6), PLDL1KEEP
	PRFM 64(R0), PLDL1KEEP
	PRFM 128(R0), PLDL1KEEP

	// set A (V0..V7) = last column, set B (V8..V15) = the one before it
	ADD  R7, R1, R9
	VLD2.P 32(R9), [V0.S4, V1.S4]
	VLD2.P 32(R9), [V2.S4, V3.S4]
	VLD2.P 32(R9), [V4.S4, V5.S4]
	VLD2 (R9), [V6.S4, V7.S4]
	PRFM 96(R9), PLDL1KEEP
	PRFM 160(R9), PLDL1KEEP
	SUB  R12, R9, R9
	VLD2.P 32(R9), [V8.S4, V9.S4]
	VLD2.P 32(R9), [V10.S4, V11.S4]
	VLD2.P 32(R9), [V12.S4, V13.S4]
	VLD2 (R9), [V14.S4, V15.S4]
	PRFM 96(R9), PLDL1KEEP
	PRFM 160(R9), PLDL1KEEP
	SUB  R12, R9, R9
	MOVD R8, R11
	CBZ  R11, hn2last

hn2pair:
	// B = B + A*w ; meanwhile reload A with the next column as its groups free up
	HN2FRONT(8, 0)
	HN2BACK(8, 9, 1, 16, 17)
	VLD2.P 32(R9), [V0.S4, V1.S4]
	HN2BACK(10, 11, 3, 18, 19)
	VLD2.P 32(R9), [V2.S4, V3.S4]
	HN2BACK(12, 13, 5, 20, 21)
	VLD2.P 32(R9), [V4.S4, V5.S4]
	HN2BACK(14, 15, 7, 22, 23)
	VLD2 (R9), [V6.S4, V7.S4]
	PRFM 96(R9), PLDL1KEEP
	PRFM 160(R9), PLDL1KEEP
	SUB  R12, R9, R9
	// A = A + B*w ; meanwhile reload B with the next column
	HN2FRONT(0, 8)
	HN2BACK(0, 1, 9, 16, 17)
	VLD2.P 32(R9), [V8.S4, V9.S4]
	HN2BACK(2, 3, 11, 18, 19)
	VLD2.P 32(R9), [V10.S4, V11.S4]
	HN2BACK(4, 5, 13, 20, 21)
	VLD2.P 32(R9), [V12.S4, V13.S4]
	HN2BACK(6, 7, 15, 22, 23)
	VLD2 (R9), [V14.S4, V15.S4]
	PRFM 96(R9), PLDL1KEEP
	PRFM 160(R9), PLDL1KEEP
	SUB  R12, R9, R9
	SUBS $1, R11, R11
	BNE  hn2pair

hn2last:
	// last step (column 0 is already in B): B = B + A*w
	HN2FRONT(8, 0)
	HN2BACK(8, 9, 1, 16, 17)
	HN2BACK(10, 11, 3, 18, 19)
	HN2BACK(12, 13, 5, 20, 21)
	HN2BACK(14, 15, 7, 22, 23)
	// dst = B * h  -> V0..V7
	FMUL4S(0, 8, 24)
	FMUL4S(1, 8, 25)
	FMUL4S(2, 10, 26)
	FMUL4S(3, 10, 27)
	FMUL4S(4, 12, 28)
	FMUL4S(5, 12, 29)
	FMUL4S(6, 14, 30)
	FMUL4S(7, 14, 31)
	FMLS4S(0, 9, 25)
	FMLS4S(2, 11, 27)
	FMLS4S(4, 13, 29)
	FMLS4S(6, 15, 31)
	FMLA4S(1, 9, 24)
	FMLA4S(3, 11, 26)
	FMLA4S(5, 13, 28)
	FMLA4S(7, 15, 30)
	VST2.P [V0.S4, V1.S4], 32(R0)
	VST2.P [V2.S4, V3.S4], 32(R0)
	VST2.P [V4.S4, V5.S4], 32(R0)
	VST2.P [V6.S4, V7.S4], 32(R0)
	ADD  $128, R1, R1
	SUBS $16, R2, R2
	BNE  hn2loop
hn2done:
	RET

// ---------------------------------------------- Converted into columns, no moments
// CU8GRPNM is CU8GRP without the moment sums (no UMULL/UADALP).
#define CU8GRPNM(ti, tq) \
	UXTL_8H(8, ti) \
	UXTL2_8H(10, ti) \
	UXTL_8H(12, tq) \
	UXTL2_8H(14, tq) \
	UXTL2_4S(9, 8) \
	UXTL_4S(8, 8) \
	UXTL2_4S(11, 10) \
	UXTL_4S(10, 10) \
	UXTL2_4S(13, 12) \
	UXTL_4S(12, 12) \
	UXTL2_4S(15, 14) \
	UXTL_4S(14, 14) \
	UCVTF4S(8, 8) \
	UCVTF4S(12, 12) \
	UCVTF4S(9, 9) \
	UCVTF4S(13, 13) \
	UCVTF4S(10, 10) \
	UCVTF4S(14, 14) \
	UCVTF4S(11, 11) \
	UCVTF4S(15, 15) \
	MOV_16B(16, 24) \
	MOV_16B(17, 25) \
	MOV_16B(18, 24) \
	MOV_16B(19, 25) \
	MOV_16B(27, 24) \
	MOV_16B(28, 25) \
	FMLAE(16, 8, 30, 0) \
	FMLAE(17, 12, 30, 2) \
	FMLAE(18, 9, 30, 0) \
	FMLAE(19, 13, 30, 2) \
	MOV_16B(12, 24) \
	MOV_16B(13, 25) \
	FMLAE(27, 10, 30, 0) \
	FMLAE(28, 14, 30, 2) \
	FMLAE(12, 11, 30, 0) \
	FMLAE(13, 15, 30, 2) \
	FMLAE(17, 8, 30, 3) \
	FMLAE(19, 9, 30, 3) \
	FMLAE(28, 10, 30, 3) \
	FMLAE(13, 11, 30, 3)

// func cu8AffineColsNMNEON(cols *complex64, src *byte, quads, stride int, k *[8]float32)
// cu8AffineColsNEON without the moments; any quads >= 0.
TEXT ·cu8AffineColsNMNEON(SB), NOSPLIT, $0-40
	MOVD cols+0(FP), R0
	MOVD src+8(FP), R1
	MOVD quads+16(FP), R2
	MOVD stride+24(FP), R3
	MOVD k+32(FP), R5
	VLD1 (R5), [V30.S4, V31.S4]
	VDUP V30.S[1], V24.S4
	VDUP V31.S[0], V25.S4
	LSL  $3, R3, R3
	CBZ  R2, cu8nmdone

cu8nmloop:
	// four rows of 16 samples: I in V0,V2,V4,V6 ; Q in V1,V3,V5,V7
	VLD2.P 32(R1), [V0.B16, V1.B16]
	VLD2.P 32(R1), [V2.B16, V3.B16]
	VLD2.P 32(R1), [V4.B16, V5.B16]
	VLD2.P 32(R1), [V6.B16, V7.B16]
	PRFM 128(R1), PLDL1KEEP
	PRFM 192(R1), PLDL1KEEP
	// byte-domain 4x16 transpose: afterwards V0,V2,V4,V6 (I) and V1,V3,V5,V7 (Q)
	// hold columns 0-3, 4-7, 8-11, 12-15, each as 4 bytes = rows 0..3.
	ZIP1_16B(8, 0, 4)
	ZIP2_16B(9, 0, 4)
	ZIP1_16B(10, 2, 6)
	ZIP2_16B(11, 2, 6)
	ZIP1_16B(12, 1, 5)
	ZIP2_16B(13, 1, 5)
	ZIP1_16B(14, 3, 7)
	ZIP2_16B(15, 3, 7)
	ZIP1_16B(0, 8, 10)
	ZIP2_16B(2, 8, 10)
	ZIP1_16B(4, 9, 11)
	ZIP2_16B(6, 9, 11)
	ZIP1_16B(1, 12, 14)
	ZIP2_16B(3, 12, 14)
	ZIP1_16B(5, 13, 15)
	ZIP2_16B(7, 13, 15)
	MOVD R0, R9

	CU8GRPNM(0, 1)
	VST2 [V16.S4, V17.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V18.S4, V19.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V27.S4, V28.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V12.S4, V13.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9

	CU8GRPNM(2, 3)
	VST2 [V16.S4, V17.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V18.S4, V19.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V27.S4, V28.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V12.S4, V13.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9

	CU8GRPNM(4, 5)
	VST2 [V16.S4, V17.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V18.S4, V19.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V27.S4, V28.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V12.S4, V13.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9

	CU8GRPNM(6, 7)
	VST2 [V16.S4, V17.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V18.S4, V19.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V27.S4, V28.S4], (R9)
	PRFM 64(R9), PLDL1KEEP
	ADD  R3, R9, R9
	VST2 [V12.S4, V13.S4], (R9)
	PRFM 64(R9), PLDL1KEEP

	ADD  $32, R0, R0
	SUBS $1, R2, R2
	BNE  cu8nmloop

cu8nmdone:
	RET
