//go:build !purego

// amd64 kernels of the 1090 MHz receiver; see adsb.go for what they compute.
// SSE2 is all they need, and enough: the work is a few percent of one core of
// the slowest processors of this kind.

#include "textflag.h"

// sliceAt24 has, by phase, the byte offsets of the first samples of eight bits,
// and sliceBy24 the weights of the four samples of each (PPM24).
DATA sliceAt24<>+0(SB)/8, $0x201c18120e080400
DATA sliceAt24<>+8(SB)/8, $0x221c18120e0a0400
DATA sliceAt24<>+16(SB)/8, $0x221c18140e0a0400
DATA sliceAt24<>+24(SB)/8, $0x221e18140e0a0600
DATA sliceAt24<>+32(SB)/8, $0x221e1814100a0600
GLOBL sliceAt24<>(SB), RODATA|NOPTR, $40

DATA sliceBy24<>+0(SB)/8, $0x0000fffefffd0005
DATA sliceBy24<>+8(SB)/8, $0x0000fffc00010003
DATA sliceBy24<>+16(SB)/8, $0xfffffffb00050001
DATA sliceBy24<>+24(SB)/8, $0x0000fffdffff0004
DATA sliceBy24<>+32(SB)/8, $0x0000fffb00030002
DATA sliceBy24<>+40(SB)/8, $0x0000fffefffd0005
DATA sliceBy24<>+48(SB)/8, $0x0000fffc00010003
DATA sliceBy24<>+56(SB)/8, $0xfffffffb00050001
DATA sliceBy24<>+64(SB)/8, $0x0000fffdffff0004
DATA sliceBy24<>+72(SB)/8, $0x0000fffb00030002
DATA sliceBy24<>+80(SB)/8, $0x0000fffefffd0005
DATA sliceBy24<>+88(SB)/8, $0x0000fffc00010003
DATA sliceBy24<>+96(SB)/8, $0xfffffffb00050001
DATA sliceBy24<>+104(SB)/8, $0x0000fffdffff0004
DATA sliceBy24<>+112(SB)/8, $0x0000fffb00030002
DATA sliceBy24<>+120(SB)/8, $0x0000fffefffd0005
DATA sliceBy24<>+128(SB)/8, $0x0000fffc00010003
DATA sliceBy24<>+136(SB)/8, $0xfffffffb00050001
DATA sliceBy24<>+144(SB)/8, $0x0000fffdffff0004
DATA sliceBy24<>+152(SB)/8, $0x0000fffb00030002
DATA sliceBy24<>+160(SB)/8, $0x0000fffefffd0005
DATA sliceBy24<>+168(SB)/8, $0x0000fffc00010003
DATA sliceBy24<>+176(SB)/8, $0xfffffffb00050001
DATA sliceBy24<>+184(SB)/8, $0x0000fffdffff0004
DATA sliceBy24<>+192(SB)/8, $0x0000fffb00030002
DATA sliceBy24<>+200(SB)/8, $0x0000fffefffd0005
DATA sliceBy24<>+208(SB)/8, $0x0000fffc00010003
DATA sliceBy24<>+216(SB)/8, $0xfffffffb00050001
DATA sliceBy24<>+224(SB)/8, $0x0000fffdffff0004
DATA sliceBy24<>+232(SB)/8, $0x0000fffb00030002
DATA sliceBy24<>+240(SB)/8, $0x0000fffefffd0005
DATA sliceBy24<>+248(SB)/8, $0x0000fffc00010003
DATA sliceBy24<>+256(SB)/8, $0xfffffffb00050001
DATA sliceBy24<>+264(SB)/8, $0x0000fffdffff0004
DATA sliceBy24<>+272(SB)/8, $0x0000fffb00030002
DATA sliceBy24<>+280(SB)/8, $0x0000fffefffd0005
DATA sliceBy24<>+288(SB)/8, $0x0000fffc00010003
DATA sliceBy24<>+296(SB)/8, $0xfffffffb00050001
DATA sliceBy24<>+304(SB)/8, $0x0000fffdffff0004
DATA sliceBy24<>+312(SB)/8, $0x0000fffb00030002
GLOBL sliceBy24<>(SB), RODATA|NOPTR, $320

// byPhase24 is where the levels of the bits of a byte start in the arrays of
// inTurn, by the phase of the first: bit i has phase p when 2i = p (mod 5).
DATA byPhase24<>+0(SB)/8, $0x0000000408020600
GLOBL byPhase24<>(SB), RODATA|NOPTR, $8

DATA msbFirst<>+0(SB)/8, $0x0010002000400080
DATA msbFirst<>+8(SB)/8, $0x0001000200040008
GLOBL msbFirst<>(SB), RODATA|NOPTR, $16

DATA ones16<>+0(SB)/8, $0x0001000100010001
DATA ones16<>+8(SB)/8, $0x0001000100010001
GLOBL ones16<>(SB), RODATA|NOPTR, $16

DATA low8<>+0(SB)/8, $0x00ff00ff00ff00ff
DATA low8<>+8(SB)/8, $0x00ff00ff00ff00ff
GLOBL low8<>(SB), RODATA|NOPTR, $16

DATA magMax<>+0(SB)/8, $0x0aaa0aaa0aaa0aaa
DATA magMax<>+8(SB)/8, $0x0aaa0aaa0aaa0aaa
GLOBL magMax<>(SB), RODATA|NOPTR, $16

// func magCU8SSE2(dst *uint16, src *byte, n int, dcI, dcQ uint16) uint64
TEXT ·magCU8SSE2(SB), NOSPLIT, $0-40
	MOVQ    dst+0(FP), DI
	MOVQ    src+8(FP), SI
	MOVQ    n+16(FP), CX
	MOVWLZX dcI+24(FP), AX
	MOVWLZX dcQ+26(FP), BX
	MOVQ    AX, X10
	MOVQ    BX, X11
	PSHUFLW $0, X10, X10
	PSHUFLW $0, X11, X11
	PUNPCKLQDQ X10, X10
	PUNPCKLQDQ X11, X11
	MOVOU   low8<>(SB), X12
	MOVOU   magMax<>(SB), X13
	MOVOU   ones16<>(SB), X14
	PXOR    X9, X9

loop:
	MOVOU   (SI), X0
	MOVO    X0, X1
	PAND    X12, X0
	PSRLW   $8, X1
	PSLLW   $4, X0
	PSLLW   $4, X1
	MOVO    X10, X2 // |I - dc| from the two saturated differences
	PSUBUSW X0, X2
	PSUBUSW X10, X0
	POR     X2, X0
	MOVO    X11, X3
	PSUBUSW X1, X3
	PSUBUSW X11, X1
	POR     X3, X1
	MOVO    X0, X2
	PMAXSW  X1, X0 // hi
	PMINSW  X2, X1 // lo
	MOVO    X0, X2
	MOVO    X0, X3
	PSRLW   $3, X3
	PSRLW   $1, X1
	PSUBW   X3, X2
	PADDW   X1, X2
	PMAXSW  X2, X0
	PMINSW  X13, X0
	MOVOU   X0, (DI)
	PMADDWL X14, X0
	PADDL   X0, X9
	ADDQ    $16, SI
	ADDQ    $16, DI
	SUBQ    $8, CX
	JNE     loop

	PXOR      X1, X1
	MOVO      X9, X2
	PUNPCKLLQ X1, X9
	PUNPCKHLQ X1, X2
	PADDQ     X2, X9
	MOVO      X9, X2
	PSRLO     $8, X2
	PADDQ     X2, X9
	MOVQ      X9, ret+32(FP)
	RET

// func gate24SSE2(dst *byte, m *uint16, n int, rise uint16)
TEXT ·gate24SSE2(SB), NOSPLIT, $0-26
	MOVQ    dst+0(FP), DI
	MOVQ    m+8(FP), SI
	MOVQ    n+16(FP), CX
	MOVWLZX rise+24(FP), AX
	MOVQ    AX, X15
	PSHUFLW $0, X15, X15
	PUNPCKLQDQ X15, X15
	PXOR    X14, X14

loop:
	MOVOU  (SI), X0
	MOVOU  2(SI), X1
	PADDW  X1, X0 // e1
	MOVOU  4(SI), X1
	MOVOU  8(SI), X2
	PMAXSW X2, X1
	MOVOU  6(SI), X2
	PADDW  X2, X1 // e2
	MOVOU  16(SI), X2
	MOVOU  20(SI), X4
	PMAXSW X4, X2
	MOVOU  18(SI), X3
	PADDW  X3, X2 // e3
	MOVOU  24(SI), X3
	PMAXSW X4, X3
	MOVOU  22(SI), X4
	PADDW  X4, X3 // e4
	MOVO   X0, X4
	PMINSW X1, X4
	PADDW  X1, X0
	PMINSW X2, X4
	PADDW  X2, X0
	PMINSW X3, X4 // the weakest pulse
	PADDW  X3, X0 // H
	MOVOU  12(SI), X5
	MOVOU  14(SI), X6
	PADDW  X6, X5
	MOVOU  26(SI), X6
	PADDW  X6, X5
	MOVOU  28(SI), X6
	PADDW  X6, X5
	MOVOU  30(SI), X6
	PADDW  X6, X5
	MOVOU  32(SI), X6
	PADDW  X6, X5
	MOVOU  34(SI), X6
	PADDW  X6, X5
	MOVOU  36(SI), X6
	PADDW  X6, X5 // Q
	MOVO   X5, X6
	MOVO   X5, X7
	PSRLW  $1, X6
	PSRLW  $3, X7
	PADDW  X7, X6
	PMAXSW X15, X6
	PADDW  X5, X6
	MOVO   X0, X7
	PSUBUSW X6, X0 // not 0 where H is above
	PCMPEQW X14, X0
	PSRLW  $3, X7
	PCMPGTW X7, X4
	PANDN  X4, X0
	PACKSSWB X0, X0
	PMOVMSKB X0, AX
	MOVB   AX, (DI)
	ADDQ   $16, SI
	INCQ   DI
	DECQ   CX
	JNE    loop
	RET

// func slicePPM24SSE2(raw *int16, m *uint16, n, phase int)
TEXT ·slicePPM24SSE2(SB), NOSPLIT, $0-32
	MOVQ raw+0(FP), DI
	MOVQ m+8(FP), SI
	MOVQ n+16(FP), CX
	MOVQ phase+24(FP), R8
	LEAQ sliceAt24<>(SB), R11
	LEAQ sliceBy24<>(SB), R12

loop:
	LEAQ    (R11)(R8*8), R9
	MOVQ    R8, R10
	SHLQ    $6, R10
	ADDQ    R12, R10
	MOVBQZX 0(R9), AX
	MOVBQZX 1(R9), BX
	MOVQ    (SI)(AX*1), X0
	MOVHPS  (SI)(BX*1), X0
	PMADDWL 0(R10), X0
	MOVBQZX 2(R9), AX
	MOVBQZX 3(R9), BX
	MOVQ    (SI)(AX*1), X1
	MOVHPS  (SI)(BX*1), X1
	PMADDWL 16(R10), X1
	MOVO    X0, X4
	SHUFPS  $0x88, X1, X0
	SHUFPS  $0xDD, X1, X4
	PADDL   X4, X0
	MOVBQZX 4(R9), AX
	MOVBQZX 5(R9), BX
	MOVQ    (SI)(AX*1), X2
	MOVHPS  (SI)(BX*1), X2
	PMADDWL 32(R10), X2
	MOVBQZX 6(R9), AX
	MOVBQZX 7(R9), BX
	MOVQ    (SI)(AX*1), X3
	MOVHPS  (SI)(BX*1), X3
	PMADDWL 48(R10), X3
	MOVO    X2, X4
	SHUFPS  $0x88, X3, X2
	SHUFPS  $0xDD, X3, X4
	PADDL   X4, X2
	PACKSSLW X2, X0
	MOVOU   X0, (DI)
	ADDQ    $16, DI
	ADDQ    $38, SI
	INCQ    R8 // eight bits are 19 samples and one tick
	CMPQ    R8, $5
	JNE     same
	XORL    R8, R8
	ADDQ    $2, SI

same:
	SUBQ $8, CX
	JNE  loop
	RET

// The decision of the eight bits in v (decision values) against X1 (levels):
// the byte is left in AX and the distances are added to X9.
#define DECIDE(v) \
	MOVO     v, X2    \
	PSUBW    X1, X2   \
	PCMPGTW  X1, v    \
	PXOR     X3, X3   \
	PSUBW    X2, X3   \
	PMAXSW   X3, X2   \
	PMADDWL  X14, X2  \
	PADDL    X2, X9   \
	PAND     X13, v   \
	PACKUSWB v, v     \
	PSADBW   X15, v   \
	MOVQ     v, AX

// The sum of the four dwords of X9 to AX.
#define SUM9 \
	PSHUFD $0x4E, X9, X2 \
	PADDL  X2, X9        \
	PSHUFD $0xB1, X9, X2 \
	PADDL  X2, X9        \
	MOVQ   X9, AX

// func decidePPM24SSE2(dst *byte, raw *int16, n int, level *[16]int16, phase int) int32
TEXT ·decidePPM24SSE2(SB), NOSPLIT, $0-44
	MOVQ  dst+0(FP), DI
	MOVQ  raw+8(FP), SI
	MOVQ  n+16(FP), CX
	MOVQ  level+24(FP), DX
	MOVQ  phase+32(FP), R8
	LEAQ  byPhase24<>(SB), R11
	MOVOU msbFirst<>(SB), X13
	MOVOU ones16<>(SB), X14
	PXOR  X15, X15
	PXOR  X9, X9

loop:
	MOVBQZX (R11)(R8*1), BX
	MOVOU   (DX)(BX*1), X1
	MOVOU   (SI), X0
	DECIDE(X0)
	MOVB    AX, (DI)
	INCQ    DI
	ADDQ    $16, SI
	INCQ    R8 // eight bits are 19 samples and one tick
	CMPQ    R8, $5
	JNE     same
	XORL    R8, R8

same:
	DECQ CX
	JNE  loop
	SUM9
	MOVL AX, ret+40(FP)
	RET

// func refinePPM24SSE2(dst, was *byte, raw *int16, n int, lv *[3][16]int16, phase int) int32
TEXT ·refinePPM24SSE2(SB), NOSPLIT, $0-52
	MOVQ    dst+0(FP), DI
	MOVQ    was+8(FP), R9
	MOVQ    raw+16(FP), SI
	MOVQ    n+24(FP), CX
	MOVQ    lv+32(FP), DX
	MOVQ    phase+40(FP), R8
	LEAQ    byPhase24<>(SB), R11
	MOVOU   msbFirst<>(SB), X13
	MOVOU   ones16<>(SB), X14
	PXOR    X15, X15
	PXOR    X9, X9
	MOVL    $1, R12 // the byte before and this one, 16 bits
	SHLL    $8, R12
	MOVBLZX (R9), AX
	ORL     AX, R12

loop:
	XORL    R13, R13 // the next byte, 0 after the last
	CMPQ    CX, $1
	JEQ     last
	MOVBLZX 1(R9), R13

last:
	MOVL    R12, AX
	SHRL    $1, AX // previous bits
	SHLL    $8, R12
	ORL     R13, R12
	MOVL    R12, BX
	SHRL    $7, BX // next bits
	MOVQ    AX, X4
	MOVQ    BX, X5
	PSHUFLW $0, X4, X4
	PSHUFLW $0, X5, X5
	PUNPCKLQDQ X4, X4
	PUNPCKLQDQ X5, X5
	PAND    X13, X4
	PAND    X13, X5
	PCMPEQW X15, X4 // where the previous bit is 0
	PCMPEQW X13, X5 // where the next bit is 1
	MOVBQZX (R11)(R8*1), BX
	MOVOU   (DX)(BX*1), X1
	MOVOU   32(DX)(BX*1), X6
	MOVOU   64(DX)(BX*1), X7
	PAND    X4, X6
	PAND    X5, X7
	PADDW   X6, X1
	PADDW   X7, X1
	MOVOU   (SI), X0
	DECIDE(X0)
	MOVB    AX, (DI)
	INCQ    DI
	INCQ    R9
	ADDQ    $16, SI
	ANDL    $0xFFFF, R12
	INCQ    R8
	CMPQ    R8, $5
	JNE     same
	XORL    R8, R8

same:
	DECQ CX
	JNE  loop
	SUM9
	MOVL AX, ret+48(FP)
	RET
