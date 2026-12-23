// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm

#include "textflag.h"

DATA fltMax<>+0(SB)/4, $0x7f7fffff
GLOBL fltMax<>(SB), RODATA|NOPTR, $4

// EPILOGUE finishes the eight candidates at byte offset OFF. A and B hold their
// minima over the even and the odd previous candidates. It stores the minimum in
// best, adds the node cost nd + lam*nb, and stores the sum in dst, or MaxFloat32
// where the minimum is not below MaxFloat32. It clobbers Y10 to Y12.
#define EPILOGUE(A, B, OFF) \
	VMINPS    B, A, A \
	VCVTDQ2PS OFF(R9), Y10 \
	VMULPS    Y15, Y10, Y10 \
	VADDPS    OFF(R8), Y10, Y10 \
	VMOVUPS   A, OFF(BX) \
	VADDPS    A, Y10, Y10 \
	VCMPPS    $0x11, Y14, A, Y11 \
	VBLENDVPS Y11, Y10, Y14, Y12 \
	VMOVUPS   Y12, OFF(DI)

// STEP adds the previous cost in B to the transition costs at OFF(R10) and keeps
// the minimum in ACC. It clobbers Y10.
#define STEP(B, OFF, ACC) \
	VADDPS OFF(R10), B, Y10 \
	VMINPS Y10, ACC, ACC

// func nmrTrellisFwdAsm(dst, best, prev, nd *float32, nb *int32, tr *float32, nCur, nPrev int, lam float32)
// Requires AVX2. Each pass of the outer loop takes a block of candidates o: 32 while more than 32
// remain, then 16, 24 or 32. The inner loop walks the previous candidates in pairs: Y8 and Y9
// hold their costs, and each has its own minimum registers, which start at MaxFloat32 as in the scalar
// loop. R10 follows the transition costs of the first of the pair and moves down one entry per
// candidate, so the second reads its costs 4 bytes lower. The sum with best comes after the sum with nd, and no product is
// fused into an add.
// DI dst, BX best, R8 nd, R9 nb, R12 tr, CX candidates left, R11 prev, R13 pairs, Y15 lam,
// Y14 MaxFloat32.
TEXT ·nmrTrellisFwdAsm(SB), NOSPLIT, $0-68
	MOVQ dst+0(FP), DI
	MOVQ best+8(FP), BX
	MOVQ prev+16(FP), R11
	MOVQ nd+24(FP), R8
	MOVQ nb+32(FP), R9
	MOVQ tr+40(FP), R12
	MOVQ nCur+48(FP), CX
	MOVQ nPrev+56(FP), R13
	VBROADCASTSS lam+64(FP), Y15
	VBROADCASTSS fltMax<>(SB), Y14
	TESTQ $1, R13
	JZ   even
	MOVL $0x7f800000, (R11)(R13*4) // +Inf partner for the unpaired last candidate
	INCQ R13
even:
	SHRQ $1, R13
block:
	MOVQ R11, SI
	MOVQ R12, R10
	MOVQ R13, DX
	VMOVAPS Y14, Y0
	VMOVAPS Y14, Y1
	VMOVAPS Y14, Y4
	VMOVAPS Y14, Y5
	CMPQ CX, $16
	JGT  wide
two:
	VBROADCASTSS (SI), Y8
	VBROADCASTSS 4(SI), Y9
	STEP(Y8, 0, Y0)
	STEP(Y8, 32, Y1)
	STEP(Y9, -4, Y4)
	STEP(Y9, 28, Y5)
	ADDQ $8, SI
	SUBQ $8, R10
	DECQ DX
	JNZ  two
	EPILOGUE(Y0, Y4, 0)
	EPILOGUE(Y1, Y5, 32)
	VZEROUPPER
	RET
wide:
	VMOVAPS Y14, Y2
	VMOVAPS Y14, Y6
	CMPQ CX, $24
	JGT  four
three:
	VBROADCASTSS (SI), Y8
	VBROADCASTSS 4(SI), Y9
	STEP(Y8, 0, Y0)
	STEP(Y8, 32, Y1)
	STEP(Y8, 64, Y2)
	STEP(Y9, -4, Y4)
	STEP(Y9, 28, Y5)
	STEP(Y9, 60, Y6)
	ADDQ $8, SI
	SUBQ $8, R10
	DECQ DX
	JNZ  three
	EPILOGUE(Y0, Y4, 0)
	EPILOGUE(Y1, Y5, 32)
	EPILOGUE(Y2, Y6, 64)
	VZEROUPPER
	RET
four:
	VMOVAPS Y14, Y3
	VMOVAPS Y14, Y7
fourloop:
	VBROADCASTSS (SI), Y8
	VBROADCASTSS 4(SI), Y9
	STEP(Y8, 0, Y0)
	STEP(Y8, 32, Y1)
	STEP(Y8, 64, Y2)
	STEP(Y8, 96, Y3)
	STEP(Y9, -4, Y4)
	STEP(Y9, 28, Y5)
	STEP(Y9, 60, Y6)
	STEP(Y9, 92, Y7)
	ADDQ $8, SI
	SUBQ $8, R10
	DECQ DX
	JNZ  fourloop
	EPILOGUE(Y0, Y4, 0)
	EPILOGUE(Y1, Y5, 32)
	EPILOGUE(Y2, Y6, 64)
	EPILOGUE(Y3, Y7, 96)
	ADDQ $128, DI
	ADDQ $128, BX
	ADDQ $128, R8
	ADDQ $128, R9
	ADDQ $128, R12
	SUBQ $32, CX
	JGT  block
	VZEROUPPER
	RET
