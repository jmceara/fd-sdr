//go:build !purego

// arm64 NEON kernels of the 1090 MHz receiver; see adsb.go for what they
// compute. As in kernels_arm64.s, the instructions the Go assembler lacks are
// emitted by WORD macros (Arm ARM C7.2), destination first.

#include "textflag.h"

#define FADD4S(d, n, m) WORD $(0x4E20D400 | ((m)<<16) | ((n)<<5) | (d))
#define FSUB4S(d, n, m) WORD $(0x4EA0D400 | ((m)<<16) | ((n)<<5) | (d))
#define FMUL4S(d, n, m) WORD $(0x6E20DC00 | ((m)<<16) | ((n)<<5) | (d))
#define FMIN4S(d, n, m) WORD $(0x4EA0F400 | ((m)<<16) | ((n)<<5) | (d))
#define FSQRT4S(d, n) WORD $(0x6EA1F800 | ((n)<<5) | (d))
#define UCVTF4S(d, n) WORD $(0x6E21D800 | ((n)<<5) | (d))
// fcvtzu Vd.4S, Vn.4S
#define FCVTZU4S(d, n) WORD $(0x6EA1B800 | ((n)<<5) | (d))
// uzp1 Vd.8H, Vn.8H, Vm.8H (the low halves of eight dwords)
#define UZP1_8H(d, n, m) WORD $(0x4E401800 | ((m)<<16) | ((n)<<5) | (d))
// uadalp Vd.4S, Vn.8H (pairwise add and accumulate)
#define UADALP4S(d, n) WORD $(0x6E606800 | ((n)<<5) | (d))
// uaddlv Dd, Vn.4S
#define UADDLV4S(d, n) WORD $(0x6EB03800 | ((n)<<5) | (d))
// umax Vd.8H, Vn.8H, Vm.8H
#define UMAX8H(d, n, m) WORD $(0x6E606400 | ((m)<<16) | ((n)<<5) | (d))
// uqadd Vd.8H, Vn.8H, Vm.8H
#define UQADD8H(d, n, m) WORD $(0x6E600C00 | ((m)<<16) | ((n)<<5) | (d))
// cmhi Vd.8H, Vn.8H, Vm.8H (unsigned n > m)
#define CMHI8H(d, n, m) WORD $(0x6E603400 | ((m)<<16) | ((n)<<5) | (d))
// addv Hd, Vn.8H
#define ADDV8H(d, n) WORD $(0x4E71B800 | ((n)<<5) | (d))

// Magnitudes of the four samples (i, q as dwords) into dword register i.
#define MAG4(i, q) \
	UCVTF4S(i, i)     \
	UCVTF4S(q, q)     \
	FSUB4S(i, i, 27)  \
	FSUB4S(q, q, 28)  \
	FMUL4S(i, i, i)   \
	FMUL4S(q, q, q)   \
	FADD4S(i, i, q)   \
	FSQRT4S(i, i)     \
	FMUL4S(i, i, 29)  \
	FADD4S(i, i, 30)  \
	FMIN4S(i, i, 31)  \
	FCVTZU4S(i, i)

// func magCU8NEON(dst *uint16, src *byte, n int, k *[5]float32) uint64
TEXT ·magCU8NEON(SB), NOSPLIT, $0-40
	MOVD   dst+0(FP), R0
	MOVD   src+8(FP), R1
	MOVD   n+16(FP), R2
	MOVD   k+24(FP), R3
	VLD1R.P 4(R3), [V27.S4]
	VLD1R.P 4(R3), [V28.S4]
	VLD1R.P 4(R3), [V29.S4]
	VLD1R.P 4(R3), [V30.S4]
	VLD1R  (R3), [V31.S4]
	VEOR   V20.B16, V20.B16, V20.B16

loop:
	VLD2.P 16(R1), [V0.B8, V1.B8]
	VUXTL  V0.B8, V0.H8
	VUXTL  V1.B8, V1.H8
	VUXTL  V0.H4, V2.S4
	VUXTL2 V0.H8, V3.S4
	VUXTL  V1.H4, V4.S4
	VUXTL2 V1.H8, V5.S4
	MAG4(2, 4)
	MAG4(3, 5)
	UZP1_8H(6, 2, 3)
	VST1.P [V6.H8], 16(R0)
	UADALP4S(20, 6)
	SUBS   $8, R2, R2
	BNE    loop

	UADDLV4S(20, 20)
	VMOV V20.D[0], R4
	MOVD R4, ret+32(FP)
	RET

DATA gateBits<>+0(SB)/8, $0x0008000400020001
DATA gateBits<>+8(SB)/8, $0x0080004000200010
GLOBL gateBits<>(SB), RODATA|NOPTR, $16

// func gate24NEON(dst *byte, m *uint16, n int, floor uint16)
// x0..x18 are the magnitudes from each position on: V0 = x0…, V1 = x8…,
// V2 = x16…, the rest by VEXT.
TEXT ·gate24NEON(SB), NOSPLIT, $0-26
	MOVD  dst+0(FP), R0
	MOVD  m+8(FP), R1
	MOVD  n+16(FP), R2
	MOVHU floor+24(FP), R3
	VDUP  R3, V30.H8
	MOVD  $gateBits<>(SB), R4
	VLD1  (R4), [V31.H8]
	VLD1.P 32(R1), [V0.H8, V1.H8]

loop:
	// The third vector is x16…x23; only x16…x25 exist, so load the last ten
	// values as two overlapping vectors.
	VLD1 (R1), [V2.H8]         // x16..x23
	ADD  $4, R1, R5            // x18..x25
	VLD1 (R5), [V3.H8]
	VEXT $2, V1.B16, V0.B16, V4.B16
	VEXT $4, V1.B16, V0.B16, V5.B16
	VEXT $6, V1.B16, V0.B16, V6.B16
	VEXT $8, V1.B16, V0.B16, V7.B16
	VEXT $10, V1.B16, V0.B16, V16.B16
	VEXT $12, V1.B16, V0.B16, V17.B16
	VEXT $14, V1.B16, V0.B16, V18.B16
	VEXT $2, V2.B16, V1.B16, V19.B16  // x9
	VEXT $4, V2.B16, V1.B16, V20.B16  // x10
	VEXT $6, V2.B16, V1.B16, V21.B16  // x11
	VEXT $8, V2.B16, V1.B16, V22.B16  // x12
	VEXT $12, V2.B16, V1.B16, V23.B16 // x14
	VEXT $14, V2.B16, V1.B16, V24.B16 // x15
	ADD  $2, R1, R5
	VLD1 (R5), [V25.H8]        // x17..x24
	UMAX8H(26, 20, 22)
	VADD V26.H8, V5.H8, V26.H8
	VADD V26.H8, V1.H8, V26.H8 // x2+x8+max(x10,x12)
	VADD V20.H8, V22.H8, V27.H8
	VADD V27.H8, V7.H8, V27.H8 // x4+x10+x12
	UMAX8H(26, 26, 27)
	VADD V0.H8, V4.H8, V28.H8
	VADD V6.H8, V19.H8, V29.H8
	VADD V28.H8, V21.H8, V28.H8
	VADD V28.H8, V29.H8, V28.H8
	VADD V26.H8, V28.H8, V26.H8 // H
	VADD V16.H8, V17.H8, V27.H8
	VADD V18.H8, V23.H8, V28.H8
	VADD V24.H8, V2.H8, V29.H8
	VADD V25.H8, V3.H8, V22.H8
	VADD V27.H8, V28.H8, V27.H8
	VADD V29.H8, V22.H8, V29.H8
	VADD V27.H8, V29.H8, V27.H8 // Q
	VUSHR $1, V27.H8, V28.H8
	UQADD8H(27, 27, 28)
	CMHI8H(28, 26, 30)
	CMHI8H(29, 26, 27)
	VAND V28.B16, V29.B16, V28.B16
	VAND V28.B16, V31.B16, V28.B16
	ADDV8H(28, 28)
	VMOV V28.B[0], R6
	MOVB R6, (R0)
	ADD  $1, R0
	VORR V1.B16, V1.B16, V0.B16
	VORR V2.B16, V2.B16, V1.B16
	ADD  $16, R1
	SUBS $1, R2, R2
	BNE  loop
	RET
