// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm

#include "textflag.h"

// The Go 1.26 assembler has no mnemonic for the float32 vector instructions, so
// they are WORD-encoded.

// func nmrTrellisFwdAsm(dst, best, prev, nd *float32, nb *int32, tr *float32, nCur, nPrev int, lam float32)
// Each block takes three vectors of candidates o, and the last one or two vectors have their own code,
// which ends the function. The inner loops walk the previous candidates one at a time: R10 (R5 in the
// last blocks) follows the transition costs and moves down one entry per candidate, and V0 to V2 keep
// the minimum, starting at MaxFloat32 as in the scalar loop. After the loop best gets the minimum and
// dst gets (nd + lam*nb) + minimum, or MaxFloat32 where the minimum is not below MaxFloat32. No product
// is fused into an add.
// R0 dst, R1 best, R2 prev, R3 nd, R4 nb, R5 tr, R6 vectors left, R7 nPrev, V30 lam, V31 MaxFloat32.
TEXT ·nmrTrellisFwdAsm(SB), NOSPLIT, $0-68
	MOVD dst+0(FP), R0
	MOVD best+8(FP), R1
	MOVD prev+16(FP), R2
	MOVD nd+24(FP), R3
	MOVD nb+32(FP), R4
	MOVD tr+40(FP), R5
	MOVD nCur+48(FP), R6
	MOVD nPrev+56(FP), R7
	FMOVS lam+64(FP), F30
	VDUP V30.S[0], V30.S4
	MOVW $0x7f7fffff, R8
	VDUP R8, V31.S4
	ADD  $3, R6
	LSR  $2, R6              // vectors

next:
	CMP $3, R6
	BLT tail
	VMOV V31.B16, V0.B16
	VMOV V31.B16, V1.B16
	VMOV V31.B16, V2.B16
	MOVD R2, R9
	MOVD R5, R10
	MOVD R7, R11
b3loop:
	VLD1R.P 4(R9), [V16.S4]
	VLD1 (R10), [V20.S4, V21.S4, V22.S4]
	SUB $4, R10
	WORD $0x4E34D614 // FADD V20.4S, V16.4S, V20.4S
	WORD $0x4E35D615 // FADD V21.4S, V16.4S, V21.4S
	WORD $0x4E36D616 // FADD V22.4S, V16.4S, V22.4S
	WORD $0x4EB4F400 // FMIN V0.4S, V0.4S, V20.4S
	WORD $0x4EB5F421 // FMIN V1.4S, V1.4S, V21.4S
	WORD $0x4EB6F442 // FMIN V2.4S, V2.4S, V22.4S
	SUBS $1, R11
	BNE b3loop
	VLD1.P 48(R4), [V4.S4, V5.S4, V6.S4]
	VLD1.P 48(R3), [V20.S4, V21.S4, V22.S4]
	WORD $0x4E21D884 // SCVTF V4.4S, V4.4S
	WORD $0x6E3EDC84 // FMUL V4.4S, V4.4S, V30.4S
	WORD $0x4E24D684 // FADD V4.4S, V20.4S, V4.4S
	WORD $0x4E20D484 // FADD V4.4S, V4.4S, V0.4S
	WORD $0x6EA0E7F4 // FCMGT V20.4S, V31.4S, V0.4S
	WORD $0x6E7F1C94 // BSL V20.16B, V4.16B, V31.16B
	WORD $0x4E21D8A5 // SCVTF V5.4S, V5.4S
	WORD $0x6E3EDCA5 // FMUL V5.4S, V5.4S, V30.4S
	WORD $0x4E25D6A5 // FADD V5.4S, V21.4S, V5.4S
	WORD $0x4E21D4A5 // FADD V5.4S, V5.4S, V1.4S
	WORD $0x6EA1E7F5 // FCMGT V21.4S, V31.4S, V1.4S
	WORD $0x6E7F1CB5 // BSL V21.16B, V5.16B, V31.16B
	WORD $0x4E21D8C6 // SCVTF V6.4S, V6.4S
	WORD $0x6E3EDCC6 // FMUL V6.4S, V6.4S, V30.4S
	WORD $0x4E26D6C6 // FADD V6.4S, V22.4S, V6.4S
	WORD $0x4E22D4C6 // FADD V6.4S, V6.4S, V2.4S
	WORD $0x6EA2E7F6 // FCMGT V22.4S, V31.4S, V2.4S
	WORD $0x6E7F1CD6 // BSL V22.16B, V6.16B, V31.16B
	VST1.P [V0.S4, V1.S4, V2.S4], 48(R1)
	VST1.P [V20.S4, V21.S4, V22.S4], 48(R0)
	ADD $48, R5
	SUBS $3, R6
	BNE next
	RET
tail:
	CMP $2, R6
	BNE b1
	VMOV V31.B16, V0.B16
	VMOV V31.B16, V1.B16
b2loop:
	VLD1R.P 4(R2), [V16.S4]
	VLD1 (R5), [V20.S4, V21.S4]
	SUB $4, R5
	WORD $0x4E34D614 // FADD V20.4S, V16.4S, V20.4S
	WORD $0x4E35D615 // FADD V21.4S, V16.4S, V21.4S
	WORD $0x4EB4F400 // FMIN V0.4S, V0.4S, V20.4S
	WORD $0x4EB5F421 // FMIN V1.4S, V1.4S, V21.4S
	SUBS $1, R7
	BNE b2loop
	VLD1 (R4), [V4.S4, V5.S4]
	VLD1 (R3), [V20.S4, V21.S4]
	WORD $0x4E21D884 // SCVTF V4.4S, V4.4S
	WORD $0x6E3EDC84 // FMUL V4.4S, V4.4S, V30.4S
	WORD $0x4E24D684 // FADD V4.4S, V20.4S, V4.4S
	WORD $0x4E20D484 // FADD V4.4S, V4.4S, V0.4S
	WORD $0x6EA0E7F4 // FCMGT V20.4S, V31.4S, V0.4S
	WORD $0x6E7F1C94 // BSL V20.16B, V4.16B, V31.16B
	WORD $0x4E21D8A5 // SCVTF V5.4S, V5.4S
	WORD $0x6E3EDCA5 // FMUL V5.4S, V5.4S, V30.4S
	WORD $0x4E25D6A5 // FADD V5.4S, V21.4S, V5.4S
	WORD $0x4E21D4A5 // FADD V5.4S, V5.4S, V1.4S
	WORD $0x6EA1E7F5 // FCMGT V21.4S, V31.4S, V1.4S
	WORD $0x6E7F1CB5 // BSL V21.16B, V5.16B, V31.16B
	VST1 [V0.S4, V1.S4], (R1)
	VST1 [V20.S4, V21.S4], (R0)
	RET
b1:
	VMOV V31.B16, V0.B16
b1loop:
	VLD1R.P 4(R2), [V16.S4]
	VLD1 (R5), [V20.S4]
	SUB $4, R5
	WORD $0x4E34D614 // FADD V20.4S, V16.4S, V20.4S
	WORD $0x4EB4F400 // FMIN V0.4S, V0.4S, V20.4S
	SUBS $1, R7
	BNE b1loop
	VLD1 (R4), [V4.S4]
	VLD1 (R3), [V20.S4]
	WORD $0x4E21D884 // SCVTF V4.4S, V4.4S
	WORD $0x6E3EDC84 // FMUL V4.4S, V4.4S, V30.4S
	WORD $0x4E24D684 // FADD V4.4S, V20.4S, V4.4S
	WORD $0x4E20D484 // FADD V4.4S, V4.4S, V0.4S
	WORD $0x6EA0E7F4 // FCMGT V20.4S, V31.4S, V0.4S
	WORD $0x6E7F1C94 // BSL V20.16B, V4.16B, V31.16B
	VST1 [V0.S4], (R1)
	VST1 [V20.S4], (R0)
	RET
