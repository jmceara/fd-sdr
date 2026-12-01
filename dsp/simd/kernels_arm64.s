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
