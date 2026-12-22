//go:build !purego

// amd64 kernels of the 1090 MHz receiver; see adsb.go for what they compute.

#include "textflag.h"

DATA words1<>+0(SB)/8, $0x0001000100010001
DATA words1<>+8(SB)/8, $0x0001000100010001
DATA words1<>+16(SB)/8, $0x0001000100010001
DATA words1<>+24(SB)/8, $0x0001000100010001
GLOBL words1<>(SB), RODATA|NOPTR, $32

DATA low8<>+0(SB)/8, $0x000000FF000000FF
DATA low8<>+8(SB)/8, $0x000000FF000000FF
DATA low8<>+16(SB)/8, $0x000000FF000000FF
DATA low8<>+24(SB)/8, $0x000000FF000000FF
GLOBL low8<>(SB), RODATA|NOPTR, $32

// Magnitudes of the four samples in the dwords of v (I + 256·Q each), as
// dwords; t is scratch.
#define MAG4(v, t) \
	MOVO     v, t       \
	PAND     X10, v     \ // I
	PSRLL    $8, t      \ // Q
	CVTPL2PS v, v       \
	CVTPL2PS t, t       \
	SUBPS    X11, v     \
	SUBPS    X12, t     \
	MULPS    v, v       \
	MULPS    t, t       \
	ADDPS    t, v       \
	SQRTPS   v, v       \
	MULPS    X13, v     \
	ADDPS    X14, v     \
	MINPS    X15, v     \
	CVTTPS2PL v, v

// func magCU8SSE2(dst *uint16, src *byte, n int, k *[5]float32) uint64
TEXT ·magCU8SSE2(SB), NOSPLIT, $0-40
	MOVQ   dst+0(FP), DI
	MOVQ   src+8(FP), SI
	MOVQ   n+16(FP), CX
	MOVQ   k+24(FP), DX
	SHRQ   $3, CX
	MOVOU  low8<>(SB), X10
	MOVSS  0(DX), X11
	SHUFPS $0, X11, X11
	MOVSS  4(DX), X12
	SHUFPS $0, X12, X12
	MOVSS  8(DX), X13
	SHUFPS $0, X13, X13
	MOVSS  12(DX), X14
	SHUFPS $0, X14, X14
	MOVSS  16(DX), X15
	SHUFPS $0, X15, X15
	MOVOU  words1<>(SB), X8
	PXOR   X9, X9
	PXOR   X7, X7

loop:
	MOVOU     (SI), X0
	MOVO      X0, X1
	PUNPCKLWL X9, X0
	PUNPCKHWL X9, X1
	MAG4(X0, X2)
	MAG4(X1, X3)
	PACKSSLW  X1, X0
	MOVOU     X0, (DI)
	PMADDWL   X8, X0
	PADDL     X0, X7
	ADDQ      $16, SI
	ADDQ      $16, DI
	DECQ      CX
	JNZ       loop

	MOVO      X7, X0
	PUNPCKLLQ X9, X0
	PUNPCKHLQ X9, X7
	PADDQ     X7, X0
	MOVO      X0, X1
	PSRLDQ    $8, X1
	PADDQ     X1, X0
	MOVQ      X0, ret+32(FP)
	RET

#define MAG8(v, t) \
	VPSRLD    $8, v, t   \
	VPAND     Y10, v, v  \
	VCVTDQ2PS v, v       \
	VCVTDQ2PS t, t       \
	VSUBPS    Y11, v, v  \
	VSUBPS    Y12, t, t  \
	VMULPS    v, v, v    \
	VMULPS    t, t, t    \
	VADDPS    t, v, v    \
	VSQRTPS   v, v       \
	VMULPS    Y13, v, v  \
	VADDPS    Y14, v, v  \
	VMINPS    Y15, v, v  \
	VCVTTPS2DQ v, v

// func magCU8AVX2(dst *uint16, src *byte, n int, k *[5]float32) uint64
TEXT ·magCU8AVX2(SB), NOSPLIT, $0-40
	MOVQ         dst+0(FP), DI
	MOVQ         src+8(FP), SI
	MOVQ         n+16(FP), CX
	MOVQ         k+24(FP), DX
	SHRQ         $4, CX
	VMOVDQU      low8<>(SB), Y10
	VBROADCASTSS 0(DX), Y11
	VBROADCASTSS 4(DX), Y12
	VBROADCASTSS 8(DX), Y13
	VBROADCASTSS 12(DX), Y14
	VBROADCASTSS 16(DX), Y15
	VMOVDQU      words1<>(SB), Y8
	VPXOR        Y7, Y7, Y7

loop:
	VPMOVZXWD (SI), Y0
	VPMOVZXWD 16(SI), Y1
	MAG8(Y0, Y2)
	MAG8(Y1, Y3)
	VPACKSSDW Y1, Y0, Y0
	VPERMQ    $0xD8, Y0, Y0
	VMOVDQU   Y0, (DI)
	VPMADDWD  Y8, Y0, Y0
	VPADDD    Y0, Y7, Y7
	ADDQ      $32, SI
	ADDQ      $32, DI
	DECQ      CX
	JNZ       loop

	VPXOR        Y9, Y9, Y9
	VPUNPCKLDQ   Y9, Y7, Y0
	VPUNPCKHDQ   Y9, Y7, Y1
	VPADDQ       Y1, Y0, Y0
	VEXTRACTI128 $1, Y0, X1
	VPADDQ       X1, X0, X0
	VPSRLDQ      $8, X0, X1
	VPADDQ       X1, X0, X0
	VMOVQ        X0, ret+32(FP)
	VZEROUPPER
	RET

// func gate24SSE2(dst *byte, m *uint16, n int, floor uint16)
// The sums of up to eight values ≤ 8191 fit in an unsigned word; the partial
// sums under PMAXSW are below 2¹⁵, so the signed maximum is right.
TEXT ·gate24SSE2(SB), NOSPLIT, $0-26
	MOVQ    dst+0(FP), DI
	MOVQ    m+8(FP), SI
	MOVQ    n+16(FP), CX
	MOVWLZX floor+24(FP), AX
	MOVQ    AX, X15
	PSHUFLW $0, X15, X15
	PSHUFD  $0, X15, X15
	PXOR    X14, X14

loop:
	MOVOU  20(SI), X1  // x10
	MOVOU  24(SI), X2  // x12
	MOVO   X1, X3
	PMAXSW X2, X3      // max(x10, x12)
	MOVOU  4(SI), X4
	PADDW  X4, X3
	MOVOU  16(SI), X4
	PADDW  X4, X3      // x2+x8+max(x10,x12)
	PADDW  X1, X2
	MOVOU  8(SI), X4
	PADDW  X4, X2      // x4+x10+x12
	PMAXSW X2, X3
	MOVOU  (SI), X4
	PADDW  X4, X3
	MOVOU  2(SI), X4
	PADDW  X4, X3
	MOVOU  6(SI), X4
	PADDW  X4, X3
	MOVOU  18(SI), X4
	PADDW  X4, X3
	MOVOU  22(SI), X4
	PADDW  X4, X3      // H
	MOVOU  10(SI), X5
	MOVOU  12(SI), X4
	PADDW  X4, X5
	MOVOU  14(SI), X4
	PADDW  X4, X5
	MOVOU  28(SI), X4
	PADDW  X4, X5
	MOVOU  30(SI), X4
	PADDW  X4, X5
	MOVOU  32(SI), X4
	PADDW  X4, X5
	MOVOU  34(SI), X4
	PADDW  X4, X5
	MOVOU  36(SI), X4
	PADDW  X4, X5      // Q
	MOVO   X5, X6
	PSRLW  $1, X6
	PADDUSW X6, X5     // Q + Q/2, saturated
	MOVO   X3, X7
	PSUBUSW X15, X3    // 0 when H ≤ floor
	PSUBUSW X5, X7     // 0 when H ≤ 1.5·Q
	PCMPEQW X14, X3
	PCMPEQW X14, X7
	POR    X7, X3      // −1 where a test failed
	PACKSSWB X3, X3
	PMOVMSKB X3, AX
	NOTL   AX
	MOVB   AX, (DI)
	INCQ   DI
	ADDQ   $16, SI
	DECQ   CX
	JNZ    loop
	RET

// func gate24AVX2(dst *byte, m *uint16, n int, floor uint16)
TEXT ·gate24AVX2(SB), NOSPLIT, $0-26
	MOVQ         dst+0(FP), DI
	MOVQ         m+8(FP), SI
	MOVQ         n+16(FP), CX
	MOVWLZX      floor+24(FP), AX
	MOVQ         AX, X15
	VPBROADCASTW X15, Y15
	VPXOR        Y14, Y14, Y14

loop:
	VMOVDQU   20(SI), Y1
	VMOVDQU   24(SI), Y2
	VPMAXUW   Y2, Y1, Y3
	VPADDW    4(SI), Y3, Y3
	VPADDW    16(SI), Y3, Y3
	VPADDW    Y1, Y2, Y2
	VPADDW    8(SI), Y2, Y2
	VPMAXUW   Y2, Y3, Y3
	VPADDW    (SI), Y3, Y3
	VPADDW    2(SI), Y3, Y3
	VPADDW    6(SI), Y3, Y3
	VPADDW    18(SI), Y3, Y3
	VPADDW    22(SI), Y3, Y3
	VMOVDQU   10(SI), Y5
	VPADDW    12(SI), Y5, Y5
	VPADDW    14(SI), Y5, Y5
	VPADDW    28(SI), Y5, Y5
	VPADDW    30(SI), Y5, Y5
	VPADDW    32(SI), Y5, Y5
	VPADDW    34(SI), Y5, Y5
	VPADDW    36(SI), Y5, Y5
	VPSRLW    $1, Y5, Y6
	VPADDUSW  Y6, Y5, Y5
	VPSUBUSW  Y15, Y3, Y4
	VPSUBUSW  Y5, Y3, Y7
	VPCMPEQW  Y14, Y4, Y4
	VPCMPEQW  Y14, Y7, Y7
	VPOR      Y7, Y4, Y4
	VEXTRACTI128 $1, Y4, X5
	VPACKSSWB X5, X4, X4
	VPMOVMSKB X4, AX
	NOTL      AX
	MOVW      AX, (DI)
	ADDQ      $2, DI
	ADDQ      $32, SI
	DECQ      CX
	JNZ       loop
	VZEROUPPER
	RET
