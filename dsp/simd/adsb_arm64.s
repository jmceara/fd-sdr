//go:build !purego

// arm64 NEON kernels of the 1090 MHz receiver; see adsb.go for what they
// compute. As in kernels_arm64.s, the instructions the Go assembler lacks are
// emitted by WORD macros (Arm ARM C7.2), destination first.

#include "textflag.h"

#define OP3(op, d, n, m) WORD $((op) | ((m)<<16) | ((n)<<5) | (d))
#define UMAX8H(d, n, m) OP3(0x6E606400, d, n, m)
#define UMIN8H(d, n, m) OP3(0x6E606C00, d, n, m)
// uabd, sabd: |n - m|
#define UABD8H(d, n, m) OP3(0x6E607400, d, n, m)
#define SABD8H(d, n, m) OP3(0x4E607400, d, n, m)
// cmhi, cmgt: n > m
#define CMHI8H(d, n, m) OP3(0x6E603400, d, n, m)
#define CMGT8H(d, n, m) OP3(0x4E603400, d, n, m)
#define CMTST8H(d, n, m) OP3(0x4E608C00, d, n, m)
// bic: n and not m
#define BIC16B(d, n, m) OP3(0x4E601C00, d, n, m)
#define MUL8H(d, n, m) OP3(0x4E609C00, d, n, m)
#define MLA8H(d, n, m) OP3(0x4E609400, d, n, m)
#define ADDP16B(d, n, m) OP3(0x4E20BC00, d, n, m)
#define UZP1_16B(d, n, m) OP3(0x4E001800, d, n, m)
#define ZIP1_2D(d, n, m) OP3(0x4EC03800, d, n, m)
#define ZIP2_2D(d, n, m) OP3(0x4EC07800, d, n, m)
// uadalp Vd.4S, Vn.8H (pairwise add and accumulate)
#define UADALP4S(d, n) WORD $(0x6E606800 | ((n)<<5) | (d))
// uaddlv Dd, Vn.4S
#define UADDLV4S(d, n) WORD $(0x6EB03800 | ((n)<<5) | (d))
// addv Hd, Vn.8H
#define ADDV8H(d, n) WORD $(0x4E71B800 | ((n)<<5) | (d))

// func magCU8NEON(dst *uint16, src *byte, n int, dcI, dcQ uint16) uint64
TEXT ·magCU8NEON(SB), NOSPLIT, $0-40
	MOVD  dst+0(FP), R0
	MOVD  src+8(FP), R1
	MOVD  n+16(FP), R2
	MOVHU dcI+24(FP), R3
	MOVHU dcQ+26(FP), R4
	VDUP  R3, V27.H8
	VDUP  R4, V28.H8
	MOVD  $2730, R5 // Mag8Max
	VDUP  R5, V31.H8
	VEOR  V20.B16, V20.B16, V20.B16

loop:
	VLD2.P  32(R1), [V0.B16, V1.B16]
	VUSHLL  $4, V0.B8, V2.H8
	VUSHLL2 $4, V0.B16, V3.H8
	VUSHLL  $4, V1.B8, V4.H8
	VUSHLL2 $4, V1.B16, V5.H8
	UABD8H(2, 2, 27)
	UABD8H(3, 3, 27)
	UABD8H(4, 4, 28)
	UABD8H(5, 5, 28)
	UMAX8H(6, 2, 4)
	UMAX8H(7, 3, 5)
	UMIN8H(2, 2, 4)
	UMIN8H(3, 3, 5)
	VUSHR   $3, V6.H8, V4.H8
	VUSHR   $3, V7.H8, V5.H8
	VSUB    V4.H8, V6.H8, V4.H8
	VSUB    V5.H8, V7.H8, V5.H8
	VUSRA   $1, V2.H8, V4.H8
	VUSRA   $1, V3.H8, V5.H8
	UMAX8H(4, 4, 6)
	UMAX8H(5, 5, 7)
	UMIN8H(4, 4, 31)
	UMIN8H(5, 5, 31)
	VST1.P  [V4.H8, V5.H8], 32(R0)
	UADALP4S(20, 4)
	UADALP4S(20, 5)
	SUBS    $16, R2, R2
	BNE     loop

	UADDLV4S(20, 20)
	VMOV V20.D[0], R4
	MOVD R4, ret+32(FP)
	RET

// slice24 has 64 bytes per phase: which samples (as byte indexes for VTBL) are
// x_0 and x_1 of four bits, which x_2 and x_3, and their weights (PPM24).
DATA slice24<>+0(SB)/8, $0x0f0e090805040100
DATA slice24<>+8(SB)/8, $0x11100b0a07060302
DATA slice24<>+16(SB)/8, $0x13120d0c09080504
DATA slice24<>+24(SB)/8, $0x15140f0e0b0a0706
DATA slice24<>+32(SB)/8, $0x0004000100030005
DATA slice24<>+40(SB)/8, $0xffff00050001fffd
DATA slice24<>+48(SB)/8, $0xfffdfffbfffcfffe
DATA slice24<>+56(SB)/8, $0x0000ffff00000000
DATA slice24<>+64(SB)/8, $0x0f0e0b0a05040100
DATA slice24<>+72(SB)/8, $0x11100d0c07060302
DATA slice24<>+80(SB)/8, $0x13120f0e09080504
DATA slice24<>+88(SB)/8, $0x151411100b0a0706
DATA slice24<>+96(SB)/8, $0x0003000500020004
DATA slice24<>+104(SB)/8, $0x0001fffd0003ffff
DATA slice24<>+112(SB)/8, $0xfffcfffefffbfffd
DATA slice24<>+120(SB)/8, $0x0000000000000000
DATA slice24<>+128(SB)/8, $0x0f0e0b0a05040100
DATA slice24<>+136(SB)/8, $0x11100d0c07060302
DATA slice24<>+144(SB)/8, $0x13120f0e09080504
DATA slice24<>+152(SB)/8, $0x151411100b0a0706
DATA slice24<>+160(SB)/8, $0x0002000400010003
DATA slice24<>+168(SB)/8, $0x0003ffff00050001
DATA slice24<>+176(SB)/8, $0xfffbfffdfffbfffc
DATA slice24<>+184(SB)/8, $0x00000000ffff0000
DATA slice24<>+192(SB)/8, $0x0f0e0b0a07060100
DATA slice24<>+200(SB)/8, $0x11100d0c09080302
DATA slice24<>+208(SB)/8, $0x13120f0e0b0a0504
DATA slice24<>+216(SB)/8, $0x151411100d0c0706
DATA slice24<>+224(SB)/8, $0x0001000300050002
DATA slice24<>+232(SB)/8, $0x00050001fffd0003
DATA slice24<>+240(SB)/8, $0xfffbfffcfffefffb
DATA slice24<>+248(SB)/8, $0xffff000000000000
DATA slice24<>+256(SB)/8, $0x11100b0a07060100
DATA slice24<>+264(SB)/8, $0x13120d0c09080302
DATA slice24<>+272(SB)/8, $0x15140f0e0b0a0504
DATA slice24<>+280(SB)/8, $0x171611100d0c0706
DATA slice24<>+288(SB)/8, $0x0005000200040001
DATA slice24<>+296(SB)/8, $0xfffd0003ffff0005
DATA slice24<>+304(SB)/8, $0xfffefffbfffdfffb
DATA slice24<>+312(SB)/8, $0x000000000000ffff
GLOBL slice24<>(SB), RODATA|NOPTR, $320

// level24 has, per phase of the first of eight bits, the byte indexes that put
// the level of each bit's phase in its lane.
DATA level24<>+0(SB)/8, $0x0302090805040100
DATA level24<>+8(SB)/8, $0x0908050401000706
DATA level24<>+16(SB)/8, $0x0504010007060302
DATA level24<>+24(SB)/8, $0x0100070603020908
DATA level24<>+32(SB)/8, $0x0706030209080504
DATA level24<>+40(SB)/8, $0x0302090805040100
DATA level24<>+48(SB)/8, $0x0908050401000706
DATA level24<>+56(SB)/8, $0x0504010007060302
DATA level24<>+64(SB)/8, $0x0100070603020908
DATA level24<>+72(SB)/8, $0x0706030209080504
GLOBL level24<>(SB), RODATA|NOPTR, $80

DATA msbFirst<>+0(SB)/8, $0x0010002000400080
DATA msbFirst<>+8(SB)/8, $0x0001000200040008
GLOBL msbFirst<>(SB), RODATA|NOPTR, $16

DATA lsbFirst<>+0(SB)/8, $0x8040201008040201
DATA lsbFirst<>+8(SB)/8, $0x8040201008040201
GLOBL lsbFirst<>(SB), RODATA|NOPTR, $16

// func gate24NEON(dst *byte, m *uint16, n int, rise uint16)
// Four registers hold the pairs p0...p31 from the current position on; each
// round of eight positions loads the next eight and the registers take turns.
TEXT ·gate24NEON(SB), NOSPLIT, $0-26
	MOVD  dst+0(FP), R0
	MOVD  m+8(FP), R1
	MOVD  n+16(FP), R2
	MOVHU rise+24(FP), R3
	VDUP  R3, V30.H8
	MOVD  $lsbFirst<>(SB), R4
	VLD1  (R4), [V31.B16]
	ADD   $2, R1, R5
	VLD1.P 16(R1), [V0.H8]
	VLD1.P 16(R5), [V29.H8]
	VADD V29.H8, V0.H8, V0.H8
	VLD1.P 16(R1), [V1.H8]
	VLD1.P 16(R5), [V29.H8]
	VADD V29.H8, V1.H8, V1.H8
	VLD1.P 16(R1), [V2.H8]
	VLD1.P 16(R5), [V29.H8]
	VADD V29.H8, V2.H8, V2.H8

loop:
	VLD1.P 16(R1), [V3.H8]
	VLD1.P 16(R5), [V29.H8]
	VADD V29.H8, V3.H8, V3.H8
	VEXT $4, V1.B16, V0.B16, V16.B16 // p2
	VEXT $6, V1.B16, V0.B16, V17.B16 // p3
	VEXT $12, V1.B16, V0.B16, V18.B16 // p6
	VEXT $2, V2.B16, V1.B16, V19.B16 // p9
	VEXT $4, V2.B16, V1.B16, V20.B16 // p10
	VEXT $6, V2.B16, V1.B16, V21.B16 // p11
	VEXT $10, V2.B16, V1.B16, V22.B16 // p13
	VEXT $14, V2.B16, V1.B16, V23.B16 // p15
	VEXT $2, V3.B16, V2.B16, V24.B16 // p17
	UMAX8H(16, 16, 17) // e2
	UMAX8H(17, 1, 19) // e3
	UMAX8H(20, 20, 21) // e4
	VADD V18.H8, V22.H8, V18.H8
	VADD V23.H8, V24.H8, V23.H8
	UMIN8H(19, 0, 16)
	VADD V0.H8, V16.H8, V16.H8
	UMIN8H(21, 17, 20)
	VADD V17.H8, V20.H8, V17.H8
	VADD V18.H8, V23.H8, V18.H8 // Q
	VADD V16.H8, V17.H8, V16.H8 // H
	UMIN8H(19, 19, 21) // the weakest pulse
	VUSHR $1, V18.H8, V22.H8
	VUSHR $3, V16.H8, V23.H8
	VUSRA $3, V18.H8, V22.H8
	CMHI8H(23, 19, 23)
	UMAX8H(22, 22, 30)
	VADD V22.H8, V18.H8, V22.H8
	CMHI8H(25, 16, 22)
	VAND V23.B16, V25.B16, V25.B16

	VLD1.P 16(R1), [V0.H8]
	VLD1.P 16(R5), [V29.H8]
	VADD V29.H8, V0.H8, V0.H8
	VEXT $4, V2.B16, V1.B16, V16.B16 // p2
	VEXT $6, V2.B16, V1.B16, V17.B16 // p3
	VEXT $12, V2.B16, V1.B16, V18.B16 // p6
	VEXT $2, V3.B16, V2.B16, V19.B16 // p9
	VEXT $4, V3.B16, V2.B16, V20.B16 // p10
	VEXT $6, V3.B16, V2.B16, V21.B16 // p11
	VEXT $10, V3.B16, V2.B16, V22.B16 // p13
	VEXT $14, V3.B16, V2.B16, V23.B16 // p15
	VEXT $2, V0.B16, V3.B16, V24.B16 // p17
	UMAX8H(16, 16, 17) // e2
	UMAX8H(17, 2, 19) // e3
	UMAX8H(20, 20, 21) // e4
	VADD V18.H8, V22.H8, V18.H8
	VADD V23.H8, V24.H8, V23.H8
	UMIN8H(19, 1, 16)
	VADD V1.H8, V16.H8, V16.H8
	UMIN8H(21, 17, 20)
	VADD V17.H8, V20.H8, V17.H8
	VADD V18.H8, V23.H8, V18.H8 // Q
	VADD V16.H8, V17.H8, V16.H8 // H
	UMIN8H(19, 19, 21) // the weakest pulse
	VUSHR $1, V18.H8, V22.H8
	VUSHR $3, V16.H8, V23.H8
	VUSRA $3, V18.H8, V22.H8
	CMHI8H(23, 19, 23)
	UMAX8H(22, 22, 30)
	VADD V22.H8, V18.H8, V22.H8
	CMHI8H(26, 16, 22)
	VAND V23.B16, V26.B16, V26.B16

	VLD1.P 16(R1), [V1.H8]
	VLD1.P 16(R5), [V29.H8]
	VADD V29.H8, V1.H8, V1.H8
	VEXT $4, V3.B16, V2.B16, V16.B16 // p2
	VEXT $6, V3.B16, V2.B16, V17.B16 // p3
	VEXT $12, V3.B16, V2.B16, V18.B16 // p6
	VEXT $2, V0.B16, V3.B16, V19.B16 // p9
	VEXT $4, V0.B16, V3.B16, V20.B16 // p10
	VEXT $6, V0.B16, V3.B16, V21.B16 // p11
	VEXT $10, V0.B16, V3.B16, V22.B16 // p13
	VEXT $14, V0.B16, V3.B16, V23.B16 // p15
	VEXT $2, V1.B16, V0.B16, V24.B16 // p17
	UMAX8H(16, 16, 17) // e2
	UMAX8H(17, 3, 19) // e3
	UMAX8H(20, 20, 21) // e4
	VADD V18.H8, V22.H8, V18.H8
	VADD V23.H8, V24.H8, V23.H8
	UMIN8H(19, 2, 16)
	VADD V2.H8, V16.H8, V16.H8
	UMIN8H(21, 17, 20)
	VADD V17.H8, V20.H8, V17.H8
	VADD V18.H8, V23.H8, V18.H8 // Q
	VADD V16.H8, V17.H8, V16.H8 // H
	UMIN8H(19, 19, 21) // the weakest pulse
	VUSHR $1, V18.H8, V22.H8
	VUSHR $3, V16.H8, V23.H8
	VUSRA $3, V18.H8, V22.H8
	CMHI8H(23, 19, 23)
	UMAX8H(22, 22, 30)
	VADD V22.H8, V18.H8, V22.H8
	CMHI8H(27, 16, 22)
	VAND V23.B16, V27.B16, V27.B16

	VLD1.P 16(R1), [V2.H8]
	VLD1.P 16(R5), [V29.H8]
	VADD V29.H8, V2.H8, V2.H8
	VEXT $4, V0.B16, V3.B16, V16.B16 // p2
	VEXT $6, V0.B16, V3.B16, V17.B16 // p3
	VEXT $12, V0.B16, V3.B16, V18.B16 // p6
	VEXT $2, V1.B16, V0.B16, V19.B16 // p9
	VEXT $4, V1.B16, V0.B16, V20.B16 // p10
	VEXT $6, V1.B16, V0.B16, V21.B16 // p11
	VEXT $10, V1.B16, V0.B16, V22.B16 // p13
	VEXT $14, V1.B16, V0.B16, V23.B16 // p15
	VEXT $2, V2.B16, V1.B16, V24.B16 // p17
	UMAX8H(16, 16, 17) // e2
	UMAX8H(17, 0, 19) // e3
	UMAX8H(20, 20, 21) // e4
	VADD V18.H8, V22.H8, V18.H8
	VADD V23.H8, V24.H8, V23.H8
	UMIN8H(19, 3, 16)
	VADD V3.H8, V16.H8, V16.H8
	UMIN8H(21, 17, 20)
	VADD V17.H8, V20.H8, V17.H8
	VADD V18.H8, V23.H8, V18.H8 // Q
	VADD V16.H8, V17.H8, V16.H8 // H
	UMIN8H(19, 19, 21) // the weakest pulse
	VUSHR $1, V18.H8, V22.H8
	VUSHR $3, V16.H8, V23.H8
	VUSRA $3, V18.H8, V22.H8
	CMHI8H(23, 19, 23)
	UMAX8H(22, 22, 30)
	VADD V22.H8, V18.H8, V22.H8
	CMHI8H(28, 16, 22)
	VAND V23.B16, V28.B16, V28.B16

	UZP1_16B(25, 25, 26)
	UZP1_16B(27, 27, 28)
	VAND   V31.B16, V25.B16, V25.B16
	VAND   V31.B16, V27.B16, V27.B16
	ADDP16B(25, 25, 27)
	ADDP16B(25, 25, 25)
	ADDP16B(25, 25, 25)
	VMOV   V25.S[0], R6
	MOVW.P R6, 4(R0)
	SUBS   $4, R2, R2
	BNE    loop
	RET

// func slicePPM24NEON(raw *int16, m *uint16, n, phase int)
TEXT ·slicePPM24NEON(SB), NOSPLIT, $0-32
	MOVD raw+0(FP), R0
	MOVD m+8(FP), R1
	MOVD n+16(FP), R2
	MOVD phase+24(FP), R3
	MOVD $slice24<>(SB), R4

loop:
	ADD  R3<<6, R4, R5
	VLD1 (R1), [V0.B16, V1.B16]
	VLD1 (R5), [V2.B16, V3.B16, V4.B16, V5.B16]
	ADD  $18, R1, R6     // 48 ticks are 9 samples and 3 ticks,
	ADD  $20, R1, R7     // or 10 when the phase wraps
	ADD  $3, R3, R8
	SUB  $2, R3, R9
	CMP  $5, R8
	CSEL GE, R7, R6, R1
	CSEL GE, R9, R8, R3
	VTBL V2.B16, [V0.B16, V1.B16], V6.B16
	VTBL V3.B16, [V0.B16, V1.B16], V7.B16
	MUL8H(16, 6, 4)
	MLA8H(16, 7, 5)

	ADD  R3<<6, R4, R5
	VLD1 (R1), [V0.B16, V1.B16]
	VLD1 (R5), [V2.B16, V3.B16, V4.B16, V5.B16]
	ADD  $18, R1, R6     // 48 ticks are 9 samples and 3 ticks,
	ADD  $20, R1, R7     // or 10 when the phase wraps
	ADD  $3, R3, R8
	SUB  $2, R3, R9
	CMP  $5, R8
	CSEL GE, R7, R6, R1
	CSEL GE, R9, R8, R3
	VTBL V2.B16, [V0.B16, V1.B16], V6.B16
	VTBL V3.B16, [V0.B16, V1.B16], V7.B16
	MUL8H(17, 6, 4)
	MLA8H(17, 7, 5)

	// x_0 and x_2 are in the low halves, x_1 and x_3 in the high ones.
	ZIP1_2D(18, 16, 17)
	ZIP2_2D(19, 16, 17)
	VADD   V18.H8, V19.H8, V18.H8
	VST1.P [V18.H8], 16(R0)
	SUBS   $8, R2, R2
	BNE    loop
	RET

// func decidePPM24NEON(dst *byte, raw *int16, n int, level *[8]int16, phase int) int32
TEXT ·decidePPM24NEON(SB), NOSPLIT, $0-44
	MOVD dst+0(FP), R0
	MOVD raw+8(FP), R1
	MOVD n+16(FP), R2
	MOVD level+24(FP), R3
	MOVD phase+32(FP), R4
	VLD1 (R3), [V0.B16]
	MOVD $level24<>(SB), R5
	MOVD $msbFirst<>(SB), R6
	VLD1 (R6), [V31.H8]
	VEOR V20.B16, V20.B16, V20.B16

loop:
	ADD    R4<<4, R5, R7
	VLD1   (R7), [V2.B16]
	VLD1.P 16(R1), [V3.H8]
	VTBL   V2.B16, [V0.B16], V4.B16
	ADD    $1, R4, R8 // eight bits are 19 samples and one tick
	CMP    $5, R8
	CSEL   EQ, ZR, R8, R4
	CMGT8H(5, 3, 4)
	SABD8H(6, 3, 4)
	VAND   V31.B16, V5.B16, V5.B16
	UADALP4S(20, 6)
	ADDV8H(5, 5)
	VMOV   V5.B[0], R9
	MOVB.P R9, 1(R0)
	SUBS   $1, R2, R2
	BNE    loop

	UADDLV4S(20, 20)
	VMOV V20.D[0], R9
	MOVW R9, ret+40(FP)
	RET

// func refinePPM24NEON(dst, was *byte, raw *int16, n int, lv *LevelsPPM24, phase int) int32
TEXT ·refinePPM24NEON(SB), NOSPLIT, $0-52
	MOVD    dst+0(FP), R0
	MOVD    was+8(FP), R10
	MOVD    raw+16(FP), R1
	MOVD    n+24(FP), R2
	MOVD    lv+32(FP), R3
	MOVD    phase+40(FP), R4
	VLD1    (R3), [V0.B16, V1.B16, V2.B16]
	MOVD    $level24<>(SB), R5
	MOVD    $msbFirst<>(SB), R6
	VLD1    (R6), [V31.H8]
	VEOR    V20.B16, V20.B16, V20.B16
	MOVD    $1, R11       // the byte before
	MOVBU.P 1(R10), R12   // the byte

loop:
	MOVD    ZR, R14       // the next one, 0 after the last
	CMP     $1, R2
	BEQ     last
	MOVBU.P 1(R10), R14

last:
	ORR    R11<<8, R12, R13
	LSR    $1, R13, R13
	LSL    $1, R12, R15
	ORR    R14>>7, R15, R15
	VDUP   R13, V16.H8 // previous bits (the high byte is not tested)
	VDUP   R15, V17.H8 // next bits
	MOVD   R12, R11
	MOVD   R14, R12
	ADD    R4<<4, R5, R7
	VLD1   (R7), [V18.B16]
	VLD1.P 16(R1), [V3.H8]
	CMTST8H(16, 16, 31)
	CMTST8H(17, 17, 31)
	VTBL   V18.B16, [V0.B16], V4.B16
	VTBL   V18.B16, [V1.B16], V5.B16
	VTBL   V18.B16, [V2.B16], V6.B16
	BIC16B(5, 5, 16)
	VAND   V17.B16, V6.B16, V6.B16
	VADD   V5.H8, V4.H8, V4.H8
	VADD   V6.H8, V4.H8, V4.H8
	ADD    $1, R4, R8
	CMP    $5, R8
	CSEL   EQ, ZR, R8, R4
	CMGT8H(5, 3, 4)
	SABD8H(6, 3, 4)
	VAND   V31.B16, V5.B16, V5.B16
	UADALP4S(20, 6)
	ADDV8H(5, 5)
	VMOV   V5.B[0], R9
	MOVB.P R9, 1(R0)
	SUBS   $1, R2, R2
	BNE    loop

	UADDLV4S(20, 20)
	VMOV V20.D[0], R9
	MOVW R9, ret+48(FP)
	RET
