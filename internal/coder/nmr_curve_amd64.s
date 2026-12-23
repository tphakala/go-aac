// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm

#include "textflag.h"

#define C8(off, v) \
	DATA curveC<>+(off+0)(SB)/8, v \
	DATA curveC<>+(off+8)(SB)/8, v \
	DATA curveC<>+(off+16)(SB)/8, v \
	DATA curveC<>+(off+24)(SB)/8, v

C8(0, $0x3ecf90973ecf9097)   // 0.4054, RoundStandard
C8(32, $0x4180000041800000)  // 16.0
C8(64, $0x7fffffff7fffffff)  // magnitude mask
C8(96, $0x0000000f0000000f)  // 15
C8(128, $0x00001fff00001fff) // 8191
C8(160, $0x7f7fffff7f7fffff) // MaxFloat32
C8(192, $0x0000010100000101) // 257
C8(224, $0x0000001500000015) // 21
C8(256, $0x4821450048214500) // 165140.0
GLOBL curveC<>(SB), RODATA|NOPTR, $288

// D.8s = BASE[M.8s] with scalar loads: gathers are slow on Intel CPUs with the
// Downfall mitigation. XD and XT are the low halves of D and of a
// temporary. Clobbers AX, BX, DI and R.
#define LOOKUP8(BASE, M, OFF, D, XD, XT, R) \
	MOVL    OFF+0(M), AX \
	MOVL    OFF+4(M), BX \
	MOVL    OFF+8(M), DI \
	MOVL    OFF+12(M), R \
	VMOVD   (BASE)(AX*4), XD \
	VPINSRD $1, (BASE)(BX*4), XD, XD \
	VPINSRD $2, (BASE)(DI*4), XD, XD \
	VPINSRD $3, (BASE)(R*4), XD, XD \
	MOVL    OFF+16(M), AX \
	MOVL    OFF+20(M), BX \
	MOVL    OFF+24(M), DI \
	MOVL    OFF+28(M), R \
	VMOVD   (BASE)(AX*4), XT \
	VPINSRD $1, (BASE)(BX*4), XT, XT \
	VPINSRD $2, (BASE)(DI*4), XT, XT \
	VPINSRD $3, (BASE)(R*4), XT, XT \
	VINSERTI128 $1, XT, D, D

// Y0, Y1 = one coefficient pair scaled by q34 and rounded, not yet truncated.
#define SCALE2 \
	VBROADCASTSS (DX), Y0 \
	VBROADCASTSS 4(DX), Y1 \
	VMULPS (R8), Y0, Y0 \
	VMULPS (R8), Y1, Y1 \
	VADDPS Y15, Y0, Y0 \
	VADDPS Y15, Y1, Y1

// Truncates Y0, Y1 to int32, stores q0 | q1<<16 and the codeword index in the pair's record.
#define INDEX2 \
	VCVTTPS2DQ Y0, Y0 \
	VCVTTPS2DQ Y1, Y1 \
	VMOVQ     (SI), X2 \
	VMOVMSKPS X2, AX \
	SHLQ      $5, AX \
	VPSLLD    $16, Y1, Y3 \
	VPOR      Y0, Y3, Y3 \
	VMOVDQU   Y3, (R13) \
	VPMADDWD  0(SP)(AX*1), Y3, Y3 \
	VPADDD    128(SP), Y3, Y3 \
	VMOVDQU   Y3, 32(R13)

// Escape index of coefficient OFF/4 into the record at REC: min(int(sqrt(a*sqrt(a)) + 0.4054), 8191), a = |in|*qs.
// An out-of-range conversion gives 0x80000000, which the unsigned minimum also clamps; such a lane is clipped later.
#define ESCINDEX(OFF, REC, A, B) \
	VBROADCASTSS OFF(SI), A \
	VANDPS  Y9, A, A \
	VMULPS  (R10), A, A \
	VSQRTPS A, B \
	VMULPS  B, A, A \
	VSQRTPS A, A \
	VADDPS  Y15, A, A \
	VCVTTPS2DQ A, A \
	VPMINUD Y8, A, A \
	VMOVDQU A, REC(R13)

// Y2, Y6 = |in|; Y7, Y8 = the dequantized magnitudes of the record's pair, escapes excepted.
// The shifts by 28 and 12 bring bit 3 of q0 and q1 to the sign, which selects values 8 to 15.
#define VALUE2 \
	VMOVDQU (R13), Y0 \
	VBROADCASTSS (SI), Y2 \
	VBROADCASTSS 4(SI), Y6 \
	VANDPS  Y9, Y2, Y2 \
	VANDPS  Y9, Y6, Y6 \
	VPERMPS Y13, Y0, Y7 \
	VPERMPS Y12, Y0, Y3 \
	VPSLLD  $28, Y0, Y4 \
	VBLENDVPS Y4, Y3, Y7, Y7 \
	VMULPS  (R9), Y7, Y7 \
	VPSRLD  $16, Y0, Y1 \
	VPERMPS Y13, Y1, Y8 \
	VPERMPS Y12, Y1, Y3 \
	VPSLLD  $12, Y0, Y4 \
	VBLENDVPS Y4, Y3, Y8, Y8 \
	VMULPS  (R9), Y8, Y8

// Replaces D by the escape value and adds the escape bits to Y5 in the lanes whose q is 16 (bit 31-SH of Y0).
// The bits are 2*log2(index)-3, read from the float exponent, or 21 where |in| >= the clipped escape in Y14.
#define ESCAPE(T, REC, SH, D) \
	LOOKUP8(R12, R13, REC, Y1, X1, X4, DX) \
	VMULPS  (R9), Y1, Y1 \
	VCVTDQ2PS REC(R13), Y3 \
	VPSRLD  $23, Y3, Y3 \
	VPADDD  Y3, Y3, Y3 \
	VPSUBD  curveC<>+192(SB), Y3, Y3 \
	VCMPPS  $13, Y14, T, Y4 \
	VBLENDVPS Y4, curveC<>+224(SB), Y3, Y3 \
	VBLENDVPS Y4, Y14, Y1, Y1 \
	VPSLLD  $SH, Y0, Y4 \
	VPSRAD  $31, Y4, Y4 \
	VBLENDVPS Y4, Y1, D, D \
	VPAND   Y4, Y3, Y3 \
	VPADDD  Y3, Y5, Y5

// cost += ((|in0|-Y7)^2 + (|in1|-Y8)^2) + bits, in the order of the scalar loop.
#define SUM2 \
	VSUBPS Y7, Y2, Y2 \
	VSUBPS Y8, Y6, Y6 \
	VMULPS Y2, Y2, Y2 \
	VMULPS Y6, Y6, Y6 \
	VADDPS Y6, Y2, Y2 \
	VPADDD Y5, Y10, Y10 \
	VCVTDQ2PS Y5, Y5 \
	VADDPS Y5, Y2, Y2 \
	VADDPS Y2, Y11, Y11

// Stores the block's sums and moves on to the next.
#define STORE(COST, BITS) \
	MOVQ COST, AX \
	MOVQ BITS, BX \
	VMOVUPS Y11, (AX) \
	VMOVDQU Y10, (BX) \
	ADDQ $32, AX \
	ADDQ $32, BX \
	MOVQ AX, COST \
	MOVQ BX, BITS

#define SLOTVARIANT(OFF, DST) \
	VPERMD OFF(DI), Y1, Y3 \
	VMOVDQU Y3, DST(SP)

// func curvePairsAsm(in, scaled, q34, iq, qs *float32, slot *int32, pow43 *[8192]float32, n int, cost *float32, bits *int32, lanes int)
//
// Frame: 0 the index multipliers by sign bits, 128 the index base, 160 one 128-byte record per pair:
// q0 | q1<<16, codeword index, escape index of each coefficient.
TEXT ·curvePairsAsm(SB), 0, $6304-88
	MOVQ q34+16(FP), R8
	MOVQ iq+24(FP), R9
	MOVQ qs+32(FP), R10
	LEAQ ·curvePairBits(SB), R11
	MOVQ pow43+48(FP), R12
	VMOVUPS curveC<>+0(SB), Y15

block:
	MOVQ in+0(FP), SI
	MOVQ scaled+8(FP), DX
	MOVQ n+56(FP), CX
	SHRQ $1, CX
	LEAQ ·curveTab(SB), DI
	MOVQ slot+40(FP), AX
	VMOVDQU (AX), Y1
	ADDQ $32, AX
	MOVQ AX, slot+40(FP)
	VMOVUPS (DI), Y13            // values 0 to 7
	VXORPS Y11, Y11, Y11         // cost
	VPXOR Y10, Y10, Y10          // bits
	VPSRLD $1, Y1, Y3
	VPTEST Y3, Y3
	JNZ large

	// Books 5 and 7 only: a row of eight 4-bit lengths by q0, shifted by q1.
	VPSLLD $31, Y1, Y12          // book 7 lanes
	VMOVDQU 640(DI), Y9
	VMOVDQU curveC<>+96(SB), Y14
small:
	SCALE2
	VCVTTPS2DQ Y0, Y0
	VCVTTPS2DQ Y1, Y1
	VMOVQ (SI), X2
	VMOVMSKPS X2, AX
	SHLQ $5, AX
	VPERMD 512(DI)(AX*1), Y0, Y3
	VPERMD Y9, Y0, Y4
	VBLENDVPS Y12, Y4, Y3, Y3
	VPSLLD $2, Y1, Y4
	VPSRLVD Y4, Y3, Y3
	VPAND Y14, Y3, Y5
	VPERMPS Y13, Y0, Y7
	VPERMPS Y13, Y1, Y8
	VBROADCASTSS (SI), Y2
	VBROADCASTSS 4(SI), Y6
	VANDPS curveC<>+64(SB), Y2, Y2
	VANDPS curveC<>+64(SB), Y6, Y6
	VMULPS (R9), Y7, Y7
	VMULPS (R9), Y8, Y8
	SUM2
	ADDQ $8, SI
	ADDQ $8, DX
	DECQ CX
	JNZ small
	JMP done

	// The rest runs in two passes: quantize and index every pair, then look up and sum. One loop
	// for both leaves the CPU waiting on the lookups and is 4 % of an encode slower (i5-7260U).
large:
	SLOTVARIANT(64, 0)
	SLOTVARIANT(96, 32)
	SLOTVARIANT(128, 64)
	SLOTVARIANT(160, 96)
	SLOTVARIANT(192, 128)
	VMOVUPS 32(DI), Y12          // values 8 to 15
	VMOVUPS curveC<>+64(SB), Y9
	LEAQ 160(SP), R13
	VPSRLD $1, Y1, Y3
	VPAND Y1, Y3, Y3
	VPTEST Y3, Y3
	JNZ escape                   // a lane in book 11

index:
	SCALE2
	INDEX2
	ADDQ $8, SI
	ADDQ $8, DX
	ADDQ $128, R13
	DECQ CX
	JNZ index
	MOVQ in+0(FP), SI
	MOVQ n+56(FP), CX
	SHRQ $1, CX
	LEAQ 160(SP), R13
sum:
	LOOKUP8(R11, R13, 32, Y5, X5, X4, DX)
	VALUE2
	SUM2
	ADDQ $8, SI
	ADDQ $128, R13
	DECQ CX
	JNZ sum
	JMP done

escape:
	VMOVUPS curveC<>+32(SB), Y14
	VMOVDQU curveC<>+128(SB), Y8
eindex:
	SCALE2
	VMINPS Y14, Y0, Y0
	VMINPS Y14, Y1, Y1
	INDEX2
	ESCINDEX(0, 64, Y2, Y4)
	ESCINDEX(4, 96, Y6, Y7)
	ADDQ $8, SI
	ADDQ $8, DX
	ADDQ $128, R13
	DECQ CX
	JNZ eindex
	MOVQ in+0(FP), SI
	MOVQ n+56(FP), CX
	SHRQ $1, CX
	LEAQ 160(SP), R13
	VMOVUPS (R9), Y14
	VMULPS curveC<>+256(SB), Y14, Y14 // clipped escape
esum:
	LOOKUP8(R11, R13, 32, Y5, X5, X4, DX)
	VALUE2
	ESCAPE(Y2, 64, 27, Y7)
	ESCAPE(Y6, 96, 11, Y8)
	SUM2
	ADDQ $8, SI
	ADDQ $128, R13
	DECQ CX
	JNZ esum

done:
	VCMPPS $2, curveC<>+160(SB), Y11, Y3 // a cost past MaxFloat32 reports no bits
	VPAND Y3, Y10, Y10
	STORE(cost+64(FP), bits+72(FP))
	ADDQ $32, R8
	ADDQ $32, R9
	ADDQ $32, R10
	SUBQ $8, lanes+80(FP)
	JGT block
	VZEROUPPER
	RET

// func curveQuadsAsm(in, scaled, q34, iq *float32, slot *int32, n int, cost *float32, bits *int32, lanes int)
//
// Frame: 0 the index multipliers of coefficients 0-1 and 2-3 by sign bits, 256 the index base, 288 the index.
TEXT ·curveQuadsAsm(SB), 0, $320-72
	MOVQ q34+16(FP), R8
	MOVQ iq+24(FP), R9
	LEAQ ·curveQuadBits(SB), R11
	VMOVUPS curveC<>+0(SB), Y15
	VMOVUPS ·curveTab(SB), Y13

qblock:
	MOVQ in+0(FP), SI
	MOVQ scaled+8(FP), DX
	MOVQ n+40(FP), CX
	SHRQ $2, CX
	LEAQ ·curveTab(SB), DI
	MOVQ slot+32(FP), AX
	VMOVDQU (AX), Y1
	ADDQ $32, AX
	MOVQ AX, slot+32(FP)
	VMOVUPS (R9), Y14
	SLOTVARIANT(224, 0)
	SLOTVARIANT(256, 32)
	SLOTVARIANT(288, 64)
	SLOTVARIANT(320, 96)
	SLOTVARIANT(352, 128)
	SLOTVARIANT(384, 160)
	SLOTVARIANT(416, 192)
	SLOTVARIANT(448, 224)
	SLOTVARIANT(480, 256)
	VXORPS Y11, Y11, Y11
	VPXOR Y10, Y10, Y10
quad:
	SCALE2
	VBROADCASTSS 8(DX), Y2
	VBROADCASTSS 12(DX), Y3
	VMULPS (R8), Y2, Y2
	VMULPS (R8), Y3, Y3
	VADDPS Y15, Y2, Y2
	VADDPS Y15, Y3, Y3
	VCVTTPS2DQ Y0, Y0
	VCVTTPS2DQ Y1, Y1
	VCVTTPS2DQ Y2, Y2
	VCVTTPS2DQ Y3, Y3
	VMOVUPS (SI), X4
	VMOVMSKPS X4, AX
	MOVQ AX, BX
	ANDQ $3, AX
	SHRQ $2, BX
	SHLQ $5, AX
	SHLQ $5, BX
	VPSLLD $16, Y1, Y4
	VPOR Y0, Y4, Y4
	VPMADDWD 0(SP)(AX*1), Y4, Y4
	VPSLLD $16, Y3, Y5
	VPOR Y2, Y5, Y5
	VPMADDWD 128(SP)(BX*1), Y5, Y5
	VPADDD Y5, Y4, Y4
	VPADDD 256(SP), Y4, Y4
	VMOVDQU Y4, 288(SP)
	LOOKUP8(R11, SP, 288, Y5, X5, X4, R13)
	VPERMPS Y13, Y0, Y0
	VPERMPS Y13, Y1, Y1
	VPERMPS Y13, Y2, Y2
	VPERMPS Y13, Y3, Y3
	VMULPS Y14, Y0, Y0
	VMULPS Y14, Y1, Y1
	VMULPS Y14, Y2, Y2
	VMULPS Y14, Y3, Y3
	VBROADCASTSS (SI), Y6
	VBROADCASTSS 4(SI), Y7
	VBROADCASTSS 8(SI), Y8
	VBROADCASTSS 12(SI), Y9
	VANDPS curveC<>+64(SB), Y6, Y6
	VANDPS curveC<>+64(SB), Y7, Y7
	VANDPS curveC<>+64(SB), Y8, Y8
	VANDPS curveC<>+64(SB), Y9, Y9
	VSUBPS Y0, Y6, Y0
	VSUBPS Y1, Y7, Y1
	VSUBPS Y2, Y8, Y2
	VSUBPS Y3, Y9, Y3
	VMULPS Y0, Y0, Y0
	VMULPS Y1, Y1, Y1
	VMULPS Y2, Y2, Y2
	VMULPS Y3, Y3, Y3
	VADDPS Y1, Y0, Y0
	VADDPS Y2, Y0, Y0
	VADDPS Y3, Y0, Y0
	VPADDD Y5, Y10, Y10
	VCVTDQ2PS Y5, Y5
	VADDPS Y5, Y0, Y0
	VADDPS Y0, Y11, Y11
	ADDQ $16, SI
	ADDQ $16, DX
	DECQ CX
	JNZ quad
	STORE(cost+48(FP), bits+56(FP))
	ADDQ $32, R8
	ADDQ $32, R9
	SUBQ $8, lanes+64(FP)
	JGT qblock
	VZEROUPPER
	RET
