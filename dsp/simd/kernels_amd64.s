//go:build !purego

// amd64 kernels of package simd: SSE2 (base architecture) and AVX2+FMA.
// Go assembler operand order is reversed from Intel's: "VSUBPS Y2, Y0, Y5"
// is Intel "vsubps ymm5, ymm0, ymm2" (Y5 = Y0 − Y2). Every function takes
// pointers and a count that is a whole number of vector blocks (the Go
// wrappers in dispatch_amd64.go handle the tail), uses unaligned loads and
// stores, leaves R14/R15/X15 alone and ends AVX code with VZEROUPPER.
//
// Complex multiply x·w with x = (xr, xi) pairs in a vector:
//   SSE2: x·(wr,wr) + swap(x)·(−wi,+wi)         (no addsubps in SSE2)
//   FMA : fmaddsub(x, (wr,wr), swap(x)·(wi,wi)) (even lanes subtract)
// The FIR dot product (dotRC*) is ported from SatWebReceiver
// crates/swr-dsp/src/simd.rs sse::dot_real_complex (relicensed under Apache-2.0 by its author): each tap is duplicated (h0 h0 h1 h1) and multiplied with the
// interleaved samples, even lanes accumulate the real part, odd lanes the
// imaginary part.

#include "textflag.h"

// −0.0 in the even (real) lanes: XOR negates them.
DATA signEven<>+0x00(SB)/4, $0x80000000
DATA signEven<>+0x04(SB)/4, $0x00000000
DATA signEven<>+0x08(SB)/4, $0x80000000
DATA signEven<>+0x0c(SB)/4, $0x00000000
DATA signEven<>+0x10(SB)/4, $0x80000000
DATA signEven<>+0x14(SB)/4, $0x00000000
DATA signEven<>+0x18(SB)/4, $0x80000000
DATA signEven<>+0x1c(SB)/4, $0x00000000
GLOBL signEven<>(SB), RODATA|NOPTR, $32

// 127.5f: CU8 is (x − 127.5)/127.5, exactly the value of the generic LUT.
DATA cu8Mid<>+0x00(SB)/4, $0x42ff0000
DATA cu8Mid<>+0x04(SB)/4, $0x42ff0000
DATA cu8Mid<>+0x08(SB)/4, $0x42ff0000
DATA cu8Mid<>+0x0c(SB)/4, $0x42ff0000
DATA cu8Mid<>+0x10(SB)/4, $0x42ff0000
DATA cu8Mid<>+0x14(SB)/4, $0x42ff0000
DATA cu8Mid<>+0x18(SB)/4, $0x42ff0000
DATA cu8Mid<>+0x1c(SB)/4, $0x42ff0000
GLOBL cu8Mid<>(SB), RODATA|NOPTR, $32

// 2^−15 = 1/32768f.
DATA cs16Scale<>+0x00(SB)/4, $0x38000000
DATA cs16Scale<>+0x04(SB)/4, $0x38000000
DATA cs16Scale<>+0x08(SB)/4, $0x38000000
DATA cs16Scale<>+0x0c(SB)/4, $0x38000000
DATA cs16Scale<>+0x10(SB)/4, $0x38000000
DATA cs16Scale<>+0x14(SB)/4, $0x38000000
DATA cs16Scale<>+0x18(SB)/4, $0x38000000
DATA cs16Scale<>+0x1c(SB)/4, $0x38000000
GLOBL cs16Scale<>(SB), RODATA|NOPTR, $32

// VPERMPS indices duplicating taps 0..3 and 4..7 of a ymm (h0 h0 h1 h1 …).
DATA dupLo<>+0x00(SB)/4, $0
DATA dupLo<>+0x04(SB)/4, $0
DATA dupLo<>+0x08(SB)/4, $1
DATA dupLo<>+0x0c(SB)/4, $1
DATA dupLo<>+0x10(SB)/4, $2
DATA dupLo<>+0x14(SB)/4, $2
DATA dupLo<>+0x18(SB)/4, $3
DATA dupLo<>+0x1c(SB)/4, $3
GLOBL dupLo<>(SB), RODATA|NOPTR, $32

DATA dupHi<>+0x00(SB)/4, $4
DATA dupHi<>+0x04(SB)/4, $4
DATA dupHi<>+0x08(SB)/4, $5
DATA dupHi<>+0x0c(SB)/4, $5
DATA dupHi<>+0x10(SB)/4, $6
DATA dupHi<>+0x14(SB)/4, $6
DATA dupHi<>+0x18(SB)/4, $7
DATA dupHi<>+0x1c(SB)/4, $7
GLOBL dupHi<>(SB), RODATA|NOPTR, $32

// ------------------------------------------------------------------ Radix-4
//
// Butterfly (both paths, registers named for the SSE2 code):
//   apc = a+c, amc = a−c, bpd = b+d, jb = j(b−d) = swap(b−d) ^ signEven
//   t0 = apc+bpd, t1 = w1·(amc−jb), t2 = w2·(apc−bpd), t3 = w3·(amc+jb)

// func radix4PassSSE2(y, a, b, c, d *complex64, s, m int, tw *complex64)
// m groups of s butterflies (s even, m ≥ 1); group p reads a..d[s·p+q] and
// writes y[s·(4p+k)+q]; its twiddles tw[3p..3p+2] are broadcast once.
TEXT ·radix4PassSSE2(SB), NOSPLIT, $0-64
	MOVQ y+0(FP), DI
	MOVQ a+8(FP), SI
	MOVQ b+16(FP), DX
	MOVQ c+24(FP), R8
	MOVQ d+32(FP), R9
	MOVQ s+40(FP), R10
	MOVQ m+48(FP), CX
	MOVQ tw+56(FP), BX
	SHLQ $3, R10                // bytes of one row of s samples
	LEAQ (DI)(R10*1), R11       // o1
	LEAQ (R11)(R10*1), R12      // o2
	LEAQ (R12)(R10*1), R13      // o3
	MOVUPS signEven<>(SB), X14

group:
	// X8/X9 = (w1r×4) / (−w1i,+w1i,…); X10/X11 = w2; X12/X13 = w3.
	MOVQ   0(BX), X8
	MOVAPS X8, X9
	SHUFPS $0x00, X8, X8
	SHUFPS $0x55, X9, X9
	XORPS  X14, X9
	MOVQ   8(BX), X10
	MOVAPS X10, X11
	SHUFPS $0x00, X10, X10
	SHUFPS $0x55, X11, X11
	XORPS  X14, X11
	MOVQ   16(BX), X12
	MOVAPS X12, X13
	SHUFPS $0x00, X12, X12
	SHUFPS $0x55, X13, X13
	XORPS  X14, X13
	XORQ   AX, AX

inner:
	MOVUPS (SI)(AX*1), X0
	MOVUPS (DX)(AX*1), X1
	MOVUPS (R8)(AX*1), X2
	MOVUPS (R9)(AX*1), X3
	MOVAPS X0, X4
	ADDPS  X2, X0           // apc
	SUBPS  X2, X4           // amc
	MOVAPS X1, X5
	ADDPS  X3, X1           // bpd
	SUBPS  X3, X5           // bmd
	PSHUFL $0xb1, X5, X5
	XORPS  X14, X5          // jb
	MOVAPS X0, X2
	ADDPS  X1, X0           // t0
	SUBPS  X1, X2           // apc − bpd
	MOVAPS X4, X3
	SUBPS  X5, X4           // amc − jb
	ADDPS  X5, X3           // amc + jb
	MOVUPS X0, (DI)(AX*1)

	PSHUFL $0xb1, X4, X6
	MULPS  X8, X4
	MULPS  X9, X6
	ADDPS  X6, X4
	MOVUPS X4, (R11)(AX*1)

	PSHUFL $0xb1, X2, X6
	MULPS  X10, X2
	MULPS  X11, X6
	ADDPS  X6, X2
	MOVUPS X2, (R12)(AX*1)

	PSHUFL $0xb1, X3, X7
	MULPS  X12, X3
	MULPS  X13, X7
	ADDPS  X7, X3
	MOVUPS X3, (R13)(AX*1)

	ADDQ $16, AX
	CMPQ AX, R10
	JB   inner

	ADDQ R10, SI
	ADDQ R10, DX
	ADDQ R10, R8
	ADDQ R10, R9
	LEAQ (DI)(R10*4), DI
	LEAQ (R11)(R10*4), R11
	LEAQ (R12)(R10*4), R12
	LEAQ (R13)(R10*4), R13
	ADDQ $24, BX
	DECQ CX
	JNZ  group
	RET

// func radix4PassAVX2(y, a, b, c, d *complex64, s, m int, tw *complex64)
// As radix4PassSSE2 with s a multiple of 4: four butterflies per step.
TEXT ·radix4PassAVX2(SB), NOSPLIT, $0-64
	MOVQ y+0(FP), DI
	MOVQ a+8(FP), SI
	MOVQ b+16(FP), DX
	MOVQ c+24(FP), R8
	MOVQ d+32(FP), R9
	MOVQ s+40(FP), R10
	MOVQ m+48(FP), CX
	MOVQ tw+56(FP), BX
	SHLQ $3, R10
	LEAQ (DI)(R10*1), R11
	LEAQ (R11)(R10*1), R12
	LEAQ (R12)(R10*1), R13
	VMOVUPS signEven<>(SB), Y14

group:
	VBROADCASTSS 0(BX), Y8   // w1r
	VBROADCASTSS 4(BX), Y9   // w1i
	VBROADCASTSS 8(BX), Y10  // w2r
	VBROADCASTSS 12(BX), Y11 // w2i
	VBROADCASTSS 16(BX), Y12 // w3r
	VBROADCASTSS 20(BX), Y13 // w3i
	XORQ         AX, AX

inner:
	VMOVUPS   (SI)(AX*1), Y0
	VMOVUPS   (DX)(AX*1), Y1
	VMOVUPS   (R8)(AX*1), Y2
	VMOVUPS   (R9)(AX*1), Y3
	VADDPS    Y2, Y0, Y4     // apc
	VSUBPS    Y2, Y0, Y5     // amc
	VADDPS    Y3, Y1, Y6     // bpd
	VSUBPS    Y3, Y1, Y7     // bmd
	VPERMILPS $0xb1, Y7, Y7
	VXORPS    Y14, Y7, Y7    // jb
	VADDPS    Y6, Y4, Y0     // t0
	VSUBPS    Y6, Y4, Y2     // apc − bpd
	VSUBPS    Y7, Y5, Y1     // amc − jb
	VADDPS    Y7, Y5, Y3     // amc + jb
	VMOVUPS   Y0, (DI)(AX*1)

	VPERMILPS      $0xb1, Y1, Y4
	VMULPS         Y9, Y4, Y4
	VFMADDSUB231PS Y8, Y1, Y4 // Y4 = Y1·w1r ∓ Y4
	VMOVUPS        Y4, (R11)(AX*1)

	VPERMILPS      $0xb1, Y2, Y5
	VMULPS         Y11, Y5, Y5
	VFMADDSUB231PS Y10, Y2, Y5
	VMOVUPS        Y5, (R12)(AX*1)

	VPERMILPS      $0xb1, Y3, Y6
	VMULPS         Y13, Y6, Y6
	VFMADDSUB231PS Y12, Y3, Y6
	VMOVUPS        Y6, (R13)(AX*1)

	ADDQ $32, AX
	CMPQ AX, R10
	JB   inner

	ADDQ R10, SI
	ADDQ R10, DX
	ADDQ R10, R8
	ADDQ R10, R9
	LEAQ (DI)(R10*4), DI
	LEAQ (R11)(R10*4), R11
	LEAQ (R12)(R10*4), R12
	LEAQ (R13)(R10*4), R13
	ADDQ $24, BX
	DECQ CX
	JNZ  group
	VZEROUPPER
	RET

// func radix4FirstSSE2(y, a, b, c, d, w1, w2, w3 *complex64, n int)
// First pass (s = 1): two butterflies per step with their own (planar)
// twiddles; the outputs y[4p..4p+3] are interleaved with UNPCKLPD/UNPCKHPD.
TEXT ·radix4FirstSSE2(SB), NOSPLIT, $0-72
	MOVQ y+0(FP), DI
	MOVQ a+8(FP), SI
	MOVQ b+16(FP), DX
	MOVQ c+24(FP), R8
	MOVQ d+32(FP), R9
	MOVQ w1+40(FP), R10
	MOVQ w2+48(FP), R11
	MOVQ w3+56(FP), R12
	MOVQ n+64(FP), CX
	SHLQ $3, CX
	XORQ AX, AX
	TESTQ CX, CX
	JZ    done
	MOVUPS signEven<>(SB), X14

loop:
	MOVUPS (SI)(AX*1), X0
	MOVUPS (DX)(AX*1), X1
	MOVUPS (R8)(AX*1), X2
	MOVUPS (R9)(AX*1), X3
	MOVAPS X0, X4
	ADDPS  X2, X0           // apc
	SUBPS  X2, X4           // amc
	MOVAPS X1, X5
	ADDPS  X3, X1           // bpd
	SUBPS  X3, X5           // bmd
	PSHUFL $0xb1, X5, X5
	XORPS  X14, X5          // jb
	MOVAPS X0, X2
	ADDPS  X1, X0           // t0
	SUBPS  X1, X2           // apc − bpd
	MOVAPS X4, X3
	SUBPS  X5, X4           // amc − jb
	ADDPS  X5, X3           // amc + jb

	MOVUPS (R10)(AX*1), X8  // w1 of both butterflies
	MOVAPS X8, X9
	SHUFPS $0xa0, X9, X9    // wr wr
	SHUFPS $0xf5, X8, X8    // wi wi
	XORPS  X14, X8          // −wi +wi
	PSHUFL $0xb1, X4, X6
	MULPS  X9, X4
	MULPS  X8, X6
	ADDPS  X6, X4           // t1

	MOVUPS (R11)(AX*1), X8
	MOVAPS X8, X9
	SHUFPS $0xa0, X9, X9
	SHUFPS $0xf5, X8, X8
	XORPS  X14, X8
	PSHUFL $0xb1, X2, X6
	MULPS  X9, X2
	MULPS  X8, X6
	ADDPS  X6, X2           // t2

	MOVUPS (R12)(AX*1), X8
	MOVAPS X8, X9
	SHUFPS $0xa0, X9, X9
	SHUFPS $0xf5, X8, X8
	XORPS  X14, X8
	PSHUFL $0xb1, X3, X6
	MULPS  X9, X3
	MULPS  X8, X6
	ADDPS  X6, X3           // t3

	MOVAPS   X0, X5
	UNPCKLPD X4, X5         // t0[p]   t1[p]
	UNPCKHPD X4, X0         // t0[p+1] t1[p+1]
	MOVAPS   X2, X6
	UNPCKLPD X3, X6         // t2[p]   t3[p]
	UNPCKHPD X3, X2         // t2[p+1] t3[p+1]
	MOVUPS   X5, (DI)
	MOVUPS   X6, 16(DI)
	MOVUPS   X0, 32(DI)
	MOVUPS   X2, 48(DI)
	ADDQ     $64, DI
	ADDQ     $16, AX
	CMPQ     AX, CX
	JB       loop

done:
	RET

// func radix4FirstAVX2(y, a, b, c, d, w1, w2, w3 *complex64, n int)
// First pass, four butterflies per step; a 4×4 transpose of complex values
// (VUNPCKLPD/VUNPCKHPD within lanes, then VPERM2F128 across) stores
// y[4p..4p+15] as four consecutive vectors.
TEXT ·radix4FirstAVX2(SB), NOSPLIT, $0-72
	MOVQ y+0(FP), DI
	MOVQ a+8(FP), SI
	MOVQ b+16(FP), DX
	MOVQ c+24(FP), R8
	MOVQ d+32(FP), R9
	MOVQ w1+40(FP), R10
	MOVQ w2+48(FP), R11
	MOVQ w3+56(FP), R12
	MOVQ n+64(FP), CX
	SHLQ $3, CX
	XORQ AX, AX
	TESTQ CX, CX
	JZ    done
	VMOVUPS signEven<>(SB), Y14

loop:
	VMOVUPS   (SI)(AX*1), Y0
	VMOVUPS   (DX)(AX*1), Y1
	VMOVUPS   (R8)(AX*1), Y2
	VMOVUPS   (R9)(AX*1), Y3
	VADDPS    Y2, Y0, Y4     // apc
	VSUBPS    Y2, Y0, Y5     // amc
	VADDPS    Y3, Y1, Y6     // bpd
	VSUBPS    Y3, Y1, Y7     // bmd
	VPERMILPS $0xb1, Y7, Y7
	VXORPS    Y14, Y7, Y7    // jb
	VADDPS    Y6, Y4, Y0     // t0
	VSUBPS    Y6, Y4, Y2     // apc − bpd
	VSUBPS    Y7, Y5, Y1     // amc − jb
	VADDPS    Y7, Y5, Y3     // amc + jb

	VMOVUPS        (R10)(AX*1), Y8
	VMOVSLDUP      Y8, Y9      // wr
	VMOVSHDUP      Y8, Y8      // wi
	VPERMILPS      $0xb1, Y1, Y4
	VMULPS         Y8, Y4, Y4
	VFMADDSUB231PS Y9, Y1, Y4  // t1

	VMOVUPS        (R11)(AX*1), Y8
	VMOVSLDUP      Y8, Y9
	VMOVSHDUP      Y8, Y8
	VPERMILPS      $0xb1, Y2, Y5
	VMULPS         Y8, Y5, Y5
	VFMADDSUB231PS Y9, Y2, Y5  // t2

	VMOVUPS        (R12)(AX*1), Y8
	VMOVSLDUP      Y8, Y9
	VMOVSHDUP      Y8, Y8
	VPERMILPS      $0xb1, Y3, Y6
	VMULPS         Y8, Y6, Y6
	VFMADDSUB231PS Y9, Y3, Y6  // t3

	VUNPCKLPD  Y4, Y0, Y7        // t0[0] t1[0] | t0[2] t1[2]
	VUNPCKHPD  Y4, Y0, Y0        // t0[1] t1[1] | t0[3] t1[3]
	VUNPCKLPD  Y6, Y5, Y1        // t2[0] t3[0] | t2[2] t3[2]
	VUNPCKHPD  Y6, Y5, Y2        // t2[1] t3[1] | t2[3] t3[3]
	VPERM2F128 $0x20, Y1, Y7, Y3 // y[4p+0..3]
	VPERM2F128 $0x20, Y2, Y0, Y4 // y[4p+4..7]
	VPERM2F128 $0x31, Y1, Y7, Y5 // y[4p+8..11]
	VPERM2F128 $0x31, Y2, Y0, Y6 // y[4p+12..15]
	VMOVUPS    Y3, (DI)
	VMOVUPS    Y4, 32(DI)
	VMOVUPS    Y5, 64(DI)
	VMOVUPS    Y6, 96(DI)
	ADDQ       $128, DI
	ADDQ       $32, AX
	CMPQ       AX, CX
	JB         loop
	VZEROUPPER

done:
	RET

// ---------------------------------------------------------------------- Mul

// func mulSSE2(dst, a, b *complex64, n int)
// Two products per iteration; n is even.
TEXT ·mulSSE2(SB), NOSPLIT, $0-32
	MOVQ dst+0(FP), DI
	MOVQ a+8(FP), SI
	MOVQ b+16(FP), DX
	MOVQ n+24(FP), CX
	SHRQ $1, CX
	JZ   done
	MOVUPS signEven<>(SB), X7

loop:
	MOVUPS (SI), X0          // ar ai
	MOVUPS (DX), X1          // br bi
	MOVAPS X1, X2
	SHUFPS $0xa0, X2, X2     // br br
	SHUFPS $0xf5, X1, X1     // bi bi
	PSHUFL $0xb1, X0, X3     // ai ar
	MULPS  X2, X0            // ar·br, ai·br
	MULPS  X1, X3            // ai·bi, ar·bi
	XORPS  X7, X3            // −ai·bi, ar·bi
	ADDPS  X3, X0
	MOVUPS X0, (DI)
	ADDQ   $16, SI
	ADDQ   $16, DX
	ADDQ   $16, DI
	DECQ   CX
	JNZ    loop

done:
	RET

// func mulAVX2(dst, a, b *complex64, n int)
// Four products per iteration; n is a multiple of 4.
TEXT ·mulAVX2(SB), NOSPLIT, $0-32
	MOVQ dst+0(FP), DI
	MOVQ a+8(FP), SI
	MOVQ b+16(FP), DX
	MOVQ n+24(FP), CX
	SHRQ $2, CX
	JZ   done

loop:
	VMOVUPS        (SI), Y0
	VMOVUPS        (DX), Y1
	VMOVSLDUP      Y1, Y2      // br br
	VMOVSHDUP      Y1, Y3      // bi bi
	VPERMILPS      $0xb1, Y0, Y4 // ai ar
	VMULPS         Y3, Y4, Y4  // ai·bi, ar·bi
	VFMADDSUB231PS Y2, Y0, Y4  // ar·br − ai·bi, ai·br + ar·bi
	VMOVUPS        Y4, (DI)
	ADDQ           $32, SI
	ADDQ           $32, DX
	ADDQ           $32, DI
	DECQ           CX
	JNZ            loop
	VZEROUPPER

done:
	RET

// ------------------------------------------------------- Power and Magnitude

// func powerSSE2(dst *float32, x *complex64, n int, scale float32)
// Four outputs per iteration; n is a multiple of 4.
TEXT ·powerSSE2(SB), NOSPLIT, $0-28
	MOVQ  dst+0(FP), DI
	MOVQ  x+8(FP), SI
	MOVQ  n+16(FP), CX
	MOVSS scale+24(FP), X6
	SHUFPS $0x00, X6, X6
	SHRQ  $2, CX
	JZ    done

loop:
	MOVUPS (SI), X0          // r0 i0 r1 i1
	MOVUPS 16(SI), X1        // r2 i2 r3 i3
	MULPS  X0, X0
	MULPS  X1, X1
	MOVAPS X0, X2
	SHUFPS $0x88, X1, X0     // r0² r1² r2² r3²
	SHUFPS $0xdd, X1, X2     // i0² i1² i2² i3²
	ADDPS  X2, X0
	MULPS  X6, X0
	MOVUPS X0, (DI)
	ADDQ   $32, SI
	ADDQ   $16, DI
	DECQ   CX
	JNZ    loop

done:
	RET

// func powerAVX2(dst *float32, x *complex64, n int, scale float32)
// Eight outputs per iteration; n is a multiple of 8. No FMA, so the result is
// the generic one bit for bit.
TEXT ·powerAVX2(SB), NOSPLIT, $0-28
	MOVQ dst+0(FP), DI
	MOVQ x+8(FP), SI
	MOVQ n+16(FP), CX
	SHRQ $3, CX
	JZ   done
	VBROADCASTSS scale+24(FP), Y6

loop:
	VMOVUPS (SI), Y0           // r0 i0 r1 i1 | r2 i2 r3 i3
	VMOVUPS 32(SI), Y1         // r4 i4 r5 i5 | r6 i6 r7 i7
	VMULPS  Y0, Y0, Y0
	VMULPS  Y1, Y1, Y1
	VSHUFPS $0x88, Y1, Y0, Y2  // r0² r1² r4² r5² | r2² r3² r6² r7²
	VSHUFPS $0xdd, Y1, Y0, Y3  // same for the imaginary parts
	VADDPS  Y3, Y2, Y2
	VPERMPD $0xd8, Y2, Y2      // 64-bit pairs 0,2,1,3: outputs in order
	VMULPS  Y6, Y2, Y2
	VMOVUPS Y2, (DI)
	ADDQ    $64, SI
	ADDQ    $32, DI
	DECQ    CX
	JNZ     loop
	VZEROUPPER

done:
	RET

// func magnitudeSSE2(dst *float32, x *complex64, n int)
TEXT ·magnitudeSSE2(SB), NOSPLIT, $0-24
	MOVQ dst+0(FP), DI
	MOVQ x+8(FP), SI
	MOVQ n+16(FP), CX
	SHRQ $2, CX
	JZ   done

loop:
	MOVUPS (SI), X0
	MOVUPS 16(SI), X1
	MULPS  X0, X0
	MULPS  X1, X1
	MOVAPS X0, X2
	SHUFPS $0x88, X1, X0
	SHUFPS $0xdd, X1, X2
	ADDPS  X2, X0
	SQRTPS X0, X0
	MOVUPS X0, (DI)
	ADDQ   $32, SI
	ADDQ   $16, DI
	DECQ   CX
	JNZ    loop

done:
	RET

// func magnitudeAVX2(dst *float32, x *complex64, n int)
TEXT ·magnitudeAVX2(SB), NOSPLIT, $0-24
	MOVQ dst+0(FP), DI
	MOVQ x+8(FP), SI
	MOVQ n+16(FP), CX
	SHRQ $3, CX
	JZ   done

loop:
	VMOVUPS (SI), Y0
	VMOVUPS 32(SI), Y1
	VMULPS  Y0, Y0, Y0
	VMULPS  Y1, Y1, Y1
	VSHUFPS $0x88, Y1, Y0, Y2
	VSHUFPS $0xdd, Y1, Y0, Y3
	VADDPS  Y3, Y2, Y2
	VPERMPD $0xd8, Y2, Y2
	VSQRTPS Y2, Y2
	VMOVUPS Y2, (DI)
	ADDQ    $64, SI
	ADDQ    $32, DI
	DECQ    CX
	JNZ     loop
	VZEROUPPER

done:
	RET

// -------------------------------------------------------------------- DotRC

// func dotRCSSE2(taps *float32, x *complex64, n int) (re, im float32)
// Eight taps per iteration, four accumulators; n is a multiple of 8.
TEXT ·dotRCSSE2(SB), NOSPLIT, $0-32
	MOVQ  taps+0(FP), SI
	MOVQ  x+8(FP), DX
	MOVQ  n+16(FP), CX
	XORPS X0, X0
	XORPS X1, X1
	XORPS X2, X2
	XORPS X3, X3
	SHRQ  $3, CX
	JZ    reduce

loop:
	MOVUPS   (SI), X4        // h0 h1 h2 h3
	MOVUPS   16(SI), X6      // h4 h5 h6 h7
	MOVAPS   X4, X5
	UNPCKLPS X4, X4          // h0 h0 h1 h1
	UNPCKHPS X5, X5          // h2 h2 h3 h3
	MOVAPS   X6, X7
	UNPCKLPS X6, X6          // h4 h4 h5 h5
	UNPCKHPS X7, X7          // h6 h6 h7 h7
	MOVUPS   (DX), X8
	MULPS    X4, X8
	ADDPS    X8, X0
	MOVUPS   16(DX), X9
	MULPS    X5, X9
	ADDPS    X9, X1
	MOVUPS   32(DX), X10
	MULPS    X6, X10
	ADDPS    X10, X2
	MOVUPS   48(DX), X11
	MULPS    X7, X11
	ADDPS    X11, X3
	ADDQ     $32, SI
	ADDQ     $64, DX
	DECQ     CX
	JNZ      loop

reduce:
	ADDPS   X1, X0
	ADDPS   X3, X2
	ADDPS   X2, X0           // re im re im
	MOVHLPS X0, X1
	ADDPS   X1, X0           // re im
	MOVSS   X0, re+24(FP)
	PSHUFL  $0x55, X0, X0
	MOVSS   X0, im+28(FP)
	RET

// func dotRCAVX2(taps *float32, x *complex64, n int) (re, im float32)
// Sixteen taps per iteration (one block of eight at the end if needed), four
// FMA accumulators; n is a multiple of 8.
TEXT ·dotRCAVX2(SB), NOSPLIT, $0-32
	MOVQ   taps+0(FP), SI
	MOVQ   x+8(FP), DX
	MOVQ   n+16(FP), CX
	VXORPS Y0, Y0, Y0
	VXORPS Y1, Y1, Y1
	VXORPS Y2, Y2, Y2
	VXORPS Y3, Y3, Y3
	VMOVUPS dupLo<>(SB), Y14
	VMOVUPS dupHi<>(SB), Y13
	CMPQ   CX, $16
	JB     tail

loop:
	VMOVUPS     (SI), Y4         // h0..h7
	VMOVUPS     32(SI), Y5       // h8..h15
	VPERMPS     Y4, Y14, Y6      // h0 h0 h1 h1 h2 h2 h3 h3
	VPERMPS     Y4, Y13, Y7      // h4 h4 … h7 h7
	VPERMPS     Y5, Y14, Y8
	VPERMPS     Y5, Y13, Y9
	VFMADD231PS (DX), Y6, Y0
	VFMADD231PS 32(DX), Y7, Y1
	VFMADD231PS 64(DX), Y8, Y2
	VFMADD231PS 96(DX), Y9, Y3
	ADDQ        $64, SI
	ADDQ        $128, DX
	SUBQ        $16, CX
	CMPQ        CX, $16
	JAE         loop

tail:
	TESTQ       CX, CX
	JZ          reduce
	VMOVUPS     (SI), Y4
	VPERMPS     Y4, Y14, Y6
	VPERMPS     Y4, Y13, Y7
	VFMADD231PS (DX), Y6, Y0
	VFMADD231PS 32(DX), Y7, Y1

reduce:
	VADDPS       Y1, Y0, Y0
	VADDPS       Y3, Y2, Y2
	VADDPS       Y2, Y0, Y0      // re im re im | re im re im
	VEXTRACTF128 $1, Y0, X1
	VADDPS       X1, X0, X0      // re im re im
	VPERMILPS    $0x4e, X0, X1   // swap 64-bit halves
	VADDPS       X1, X0, X0      // re im re im
	VMOVSS       X0, re+24(FP)
	VPERMILPS    $0x55, X0, X1
	VMOVSS       X1, im+28(FP)
	VZEROUPPER
	RET

// ---------------------------------------------------------------- CU8, CS16

// func cu8SSE2(dst *complex64, src *byte, n int)
// Eight samples (16 bytes) per iteration; n is a multiple of 8.
TEXT ·cu8SSE2(SB), NOSPLIT, $0-24
	MOVQ dst+0(FP), DI
	MOVQ src+8(FP), SI
	MOVQ n+16(FP), CX
	SHRQ $3, CX
	JZ   done
	PXOR   X7, X7
	MOVUPS cu8Mid<>(SB), X6

loop:
	MOVOU     (SI), X0
	MOVO      X0, X2
	PUNPCKLBW X7, X0         // bytes 0..7 → words
	PUNPCKHBW X7, X2         // bytes 8..15 → words
	MOVO      X0, X1
	PUNPCKLWL X7, X0         // → dwords 0..3
	PUNPCKHWL X7, X1         // 4..7
	MOVO      X2, X3
	PUNPCKLWL X7, X2         // 8..11
	PUNPCKHWL X7, X3         // 12..15
	CVTPL2PS  X0, X0
	CVTPL2PS  X1, X1
	CVTPL2PS  X2, X2
	CVTPL2PS  X3, X3
	SUBPS     X6, X0
	SUBPS     X6, X1
	SUBPS     X6, X2
	SUBPS     X6, X3
	DIVPS     X6, X0
	DIVPS     X6, X1
	DIVPS     X6, X2
	DIVPS     X6, X3
	MOVUPS    X0, (DI)
	MOVUPS    X1, 16(DI)
	MOVUPS    X2, 32(DI)
	MOVUPS    X3, 48(DI)
	ADDQ      $16, SI
	ADDQ      $64, DI
	DECQ      CX
	JNZ       loop

done:
	RET

// func cu8AVX2(dst *complex64, src *byte, n int)
// Eight samples (16 bytes) per iteration; n is a multiple of 8.
TEXT ·cu8AVX2(SB), NOSPLIT, $0-24
	MOVQ dst+0(FP), DI
	MOVQ src+8(FP), SI
	MOVQ n+16(FP), CX
	SHRQ $3, CX
	JZ   done
	VMOVUPS cu8Mid<>(SB), Y6

loop:
	VPMOVZXBD (SI), Y0       // bytes 0..7 → dwords
	VPMOVZXBD 8(SI), Y1      // bytes 8..15
	VCVTDQ2PS Y0, Y0
	VCVTDQ2PS Y1, Y1
	VSUBPS    Y6, Y0, Y0
	VSUBPS    Y6, Y1, Y1
	VDIVPS    Y6, Y0, Y0
	VDIVPS    Y6, Y1, Y1
	VMOVUPS   Y0, (DI)
	VMOVUPS   Y1, 32(DI)
	ADDQ      $16, SI
	ADDQ      $64, DI
	DECQ      CX
	JNZ       loop
	VZEROUPPER

done:
	RET

// func cs16SSE2(dst *complex64, src *byte, n int)
// Four samples (16 bytes) per iteration; n is a multiple of 4.
TEXT ·cs16SSE2(SB), NOSPLIT, $0-24
	MOVQ dst+0(FP), DI
	MOVQ src+8(FP), SI
	MOVQ n+16(FP), CX
	SHRQ $2, CX
	JZ   done
	MOVUPS cs16Scale<>(SB), X6

loop:
	MOVOU     (SI), X0
	MOVO      X0, X1
	PUNPCKLWL X0, X0         // dword k = w_k:w_k
	PUNPCKHWL X1, X1
	PSRAL     $16, X0        // sign-extend
	PSRAL     $16, X1
	CVTPL2PS  X0, X0
	CVTPL2PS  X1, X1
	MULPS     X6, X0
	MULPS     X6, X1
	MOVUPS    X0, (DI)
	MOVUPS    X1, 16(DI)
	ADDQ      $16, SI
	ADDQ      $32, DI
	DECQ      CX
	JNZ       loop

done:
	RET

// func cs16AVX2(dst *complex64, src *byte, n int)
// Eight samples (32 bytes) per iteration; n is a multiple of 8.
TEXT ·cs16AVX2(SB), NOSPLIT, $0-24
	MOVQ dst+0(FP), DI
	MOVQ src+8(FP), SI
	MOVQ n+16(FP), CX
	SHRQ $3, CX
	JZ   done
	VMOVUPS cs16Scale<>(SB), Y6

loop:
	VPMOVSXWD (SI), Y0       // words 0..7 → dwords
	VPMOVSXWD 16(SI), Y1     // words 8..15
	VCVTDQ2PS Y0, Y0
	VCVTDQ2PS Y1, Y1
	VMULPS    Y6, Y0, Y0
	VMULPS    Y6, Y1, Y1
	VMOVUPS   Y0, (DI)
	VMOVUPS   Y1, 32(DI)
	ADDQ      $32, SI
	ADDQ      $64, DI
	DECQ      CX
	JNZ       loop
	VZEROUPPER

done:
	RET
