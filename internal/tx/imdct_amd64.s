// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm

#include "textflag.h"

// round is 2^30 in every 64-bit lane, the rounding term of cmul. negEven negates the even 32-bit lanes under
// VPSIGND. A 64-bit sum is shifted right by 31 logically; only its low 32 bits are kept, and those are the
// ones the arithmetic shift of the scalar code gives. For the odd lanes a doubling moves them to the top half.
DATA round<>+0(SB)/8, $0x40000000
GLOBL round<>(SB), RODATA|NOPTR, $8
DATA negEven<>+0(SB)/8, $0x00000001ffffffff
GLOBL negEven<>(SB), RODATA|NOPTR, $8

// D = the packed cmul of (RE, IM) and (WR, WI), 32-bit values in the even lanes. RE, IM and T are clobbered.
// OPRE, OPIM are VPSUBQ, VPADDQ, or VPADDQ, VPSUBQ for the conjugate (WR, -WI).
#define CMUL(RE, IM, WR, WI, OPRE, OPIM, T, D) \
	VPMULDQ WR, RE, D \
	VPMULDQ WI, IM, T \
	VPMULDQ WR, IM, IM \
	VPMULDQ WI, RE, RE \
	OPRE    T, D, D \
	VPADDQ  Y15, D, D \
	VPSRLQ  $31, D, D \
	OPIM    RE, IM, IM \
	VPADDQ  Y15, IM, IM \
	VPADDQ  IM, IM, IM \
	VPBLENDD $0xAA, IM, D, D

// TWIDDLE is transform: Y6 = the C's {t1, t2}, Y7 = {t5, t6}, from the third and fourth quarter in Y2, Y3.
#define TWIDDLE() \
	VMOVSHDUP (R10), Y4 \
	VMOVSHDUP (R11), Y5 \
	CMUL(Y2, Y4, Y0, Y1, VPADDQ, VPSUBQ, Y7, Y6) \
	CMUL(Y3, Y5, Y0, Y1, VPSUBQ, VPADDQ, Y8, Y7)

// BUTTER is butterflies on the four quarters at DI, R9, R10, R11.
#define BUTTER() \
	VPADDD  Y6, Y7, Y8 \
	VPSUBD  Y6, Y7, Y9 \
	VPSHUFD $0xB1, Y9, Y9 \
	VPSIGND Y14, Y9, Y9 \
	VMOVDQU (DI), Y2 \
	VMOVDQU (R9), Y3 \
	VPADDD  Y8, Y2, Y4 \
	VPSUBD  Y8, Y2, Y5 \
	VMOVDQU Y4, (DI) \
	VMOVDQU Y5, (R10) \
	VPADDD  Y9, Y3, Y4 \
	VPSUBD  Y9, Y3, Y5 \
	VMOVDQU Y4, (R9) \
	VMOVDQU Y5, (R11)

// func srCombineAsm(z *complex32, cos *int32, n int)
TEXT ·srCombineAsm(SB), NOSPLIT, $0-24
	MOVQ z+0(FP), DI
	MOVQ cos+8(FP), SI
	MOVQ n+16(FP), CX
	LEAQ (SI)(CX*8), R8
	MOVQ CX, AX
	SHLQ $4, AX
	LEAQ (DI)(AX*1), R9
	LEAQ (R9)(AX*1), R10
	LEAQ (R10)(AX*1), R11
	VPBROADCASTQ round<>+0(SB), Y15
	VPBROADCASTQ negEven<>+0(SB), Y14
	SHRQ $1, CX
combine:
	VPMOVZXDQ (SI), Y0
	VPSHUFD $0x1B, -12(R8), X1
	VPMOVZXDQ X1, Y1
	VMOVDQU (R10), Y2
	VMOVDQU (R11), Y3
	TWIDDLE()
	BUTTER()
	ADDQ $16, SI
	SUBQ $16, R8
	ADDQ $32, DI
	ADDQ $32, R9
	ADDQ $32, R10
	ADDQ $32, R11
	DECQ CX
	JNZ  combine
	VZEROUPPER
	RET

// func fft16CombineAsm(z *complex32, cos *int32): the last stage of fft16, whose first lane is untwiddled.
TEXT ·fft16CombineAsm(SB), NOSPLIT, $0-16
	MOVQ z+0(FP), DI
	MOVQ cos+8(FP), SI
	LEAQ 32(DI), R9
	LEAQ 64(DI), R10
	LEAQ 96(DI), R11
	VPBROADCASTQ round<>+0(SB), Y15
	VPBROADCASTQ negEven<>+0(SB), Y14
	VPMOVZXDQ (SI), Y0
	VPSHUFD $0x1B, 4(SI), X1
	VPMOVZXDQ X1, Y1
	VMOVDQU (R10), Y2
	VMOVDQU (R11), Y3
	TWIDDLE()
	VPBLENDD $0x03, (R10), Y6, Y6
	VPBLENDD $0x03, (R11), Y7, Y7
	BUTTER()
	VZEROUPPER
	RET

// func imdctPreAsm(z *complex32, src, m *int32, exp *complex32, half int)
TEXT ·imdctPreAsm(SB), NOSPLIT, $0-40
	MOVQ z+0(FP), DI
	MOVQ src+8(FP), SI
	MOVQ m+16(FP), DX
	MOVQ exp+24(FP), R8
	MOVQ half+32(FP), CX
	LEAQ -4(SI)(CX*8), R9        // &src[n-1]
	VPBROADCASTQ round<>+0(SB), Y15
	SHRQ $2, CX
pre:
	MOVLQSX (DX), AX
	MOVLQSX 4(DX), BX
	MOVLQSX 8(DX), R10
	MOVLQSX 12(DX), R11
	VMOVD (SI)(AX*4), X4
	VMOVD (SI)(R10*4), X5
	NEGQ AX
	NEGQ R10
	VMOVD (R9)(AX*4), X2
	VMOVD (R9)(R10*4), X3
	VPINSRD $2, (SI)(BX*4), X4, X4
	VPINSRD $2, (SI)(R11*4), X5, X5
	NEGQ BX
	NEGQ R11
	VPINSRD $2, (R9)(BX*4), X2, X2
	VPINSRD $2, (R9)(R11*4), X3, X3
	VINSERTI128 $1, X5, Y4, Y4   // im in even lanes
	VINSERTI128 $1, X3, Y2, Y2   // re in even lanes
	VMOVDQU (R8), Y0
	VMOVSHDUP (R8), Y1
	CMUL(Y2, Y4, Y0, Y1, VPSUBQ, VPADDQ, Y7, Y6)
	VMOVDQU Y6, (DI)
	ADDQ $16, DX
	ADDQ $32, DI
	ADDQ $32, R8
	DECQ CX
	JNZ  pre
	VZEROUPPER
	RET

// A = e.im*z.im - e.re*z.re (low halves), B = e.re*z.im + e.im*z.re (64-bit, rounded, unshifted)
#define POST(ZP, EP, A, B) \
	VMOVDQU ZP, Y0 \
	VMOVDQU EP, Y1 \
	VMOVSHDUP ZP, Y2 \
	VMOVSHDUP EP, Y3 \
	VPMULDQ Y3, Y2, A \
	VPMULDQ Y1, Y0, Y4 \
	VPSUBQ  Y4, A, A \
	VPADDQ  Y15, A, A \
	VPSRLQ  $31, A, A \
	VPMULDQ Y1, Y2, B \
	VPMULDQ Y3, Y0, Y4 \
	VPADDQ  Y4, B, B \
	VPADDQ  Y15, B, B

// func imdctPostAsm(dst *int32, z, exp *complex32, quarter int)
TEXT ·imdctPostAsm(SB), NOSPLIT, $0-32
	MOVQ dst+0(FP), DI
	MOVQ z+8(FP), SI
	MOVQ exp+16(FP), DX
	MOVQ quarter+24(FP), CX
	MOVQ CX, AX
	SHLQ $3, AX                  // byte offset of the middle
	MOVQ AX, BX
	VPBROADCASTQ round<>+0(SB), Y15
	SHRQ $2, CX
post:
	SUBQ $32, AX
	POST((SI)(AX*1), (DX)(AX*1), Y8, Y9)
	POST((SI)(BX*1), (DX)(BX*1), Y10, Y11)
	VPERMQ  $0x1B, Y9, Y9
	VPERMQ  $0x1B, Y11, Y11
	VPADDQ  Y9, Y9, Y9
	VPADDQ  Y11, Y11, Y11
	VPBLENDD $0xAA, Y11, Y8, Y8
	VPBLENDD $0xAA, Y9, Y10, Y10
	VMOVDQU Y8, (DI)(AX*1)
	VMOVDQU Y10, (DI)(BX*1)
	ADDQ $32, BX
	DECQ CX
	JNZ  post
	VZEROUPPER
	RET
