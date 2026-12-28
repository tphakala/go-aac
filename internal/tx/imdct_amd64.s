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
// Z2, Z3 name them once more, as memory where they come from there. Y2 to Y5 and Y8 are clobbered.
#define TWIDDLE(Z2, Z3) \
	VMOVSHDUP Z2, Y4 \
	VMOVSHDUP Z3, Y5 \
	CMUL(Y2, Y4, Y0, Y1, VPADDQ, VPSUBQ, Y7, Y6) \
	CMUL(Y3, Y5, Y0, Y1, VPSUBQ, VPADDQ, Y8, Y7)

// BUTTER is butterflies: the first and second quarter in Y10, Y11 and the output of TWIDDLE give the four
// quarters at Z0 to Z3.
#define BUTTER(Z0, Z1, Z2, Z3) \
	VPADDD  Y6, Y7, Y8 \
	VPSUBD  Y6, Y7, Y9 \
	VPSHUFD $0xB1, Y9, Y9 \
	VPSIGND Y14, Y9, Y9 \
	VPADDD  Y8, Y10, Y4 \
	VPSUBD  Y8, Y10, Y5 \
	VMOVDQU Y4, Z0 \
	VMOVDQU Y5, Z2 \
	VPADDD  Y9, Y11, Y4 \
	VPSUBD  Y9, Y11, Y5 \
	VMOVDQU Y4, Z1 \
	VMOVDQU Y5, Z3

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
	VMOVDQU (DI), Y10
	VMOVDQU (R9), Y11
	TWIDDLE((R10), (R11))
	BUTTER((DI), (R9), (R10), (R11))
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

// The masks of the leaves: signs for VPSIGND, and swapHigh for VPSHUFB, which swaps re and im in the upper half.
DATA signPairs<>+0(SB)/8, $0x0000000100000001 // + + - -
DATA signPairs<>+8(SB)/8, $0xffffffffffffffff
DATA signPairs<>+16(SB)/8, $0x0000000100000001
DATA signPairs<>+24(SB)/8, $0xffffffffffffffff
GLOBL signPairs<>(SB), RODATA|NOPTR, $32
DATA signFFT4<>+0(SB)/8, $0x0000000100000001 // + + + - - - - +
DATA signFFT4<>+8(SB)/8, $0xffffffff00000001
DATA signFFT4<>+16(SB)/8, $0xffffffffffffffff
DATA signFFT4<>+24(SB)/8, $0x00000001ffffffff
GLOBL signFFT4<>(SB), RODATA|NOPTR, $32
DATA signHigh<>+0(SB)/8, $0x0000000100000001 // + + + + - - - -
DATA signHigh<>+8(SB)/8, $0x0000000100000001
DATA signHigh<>+16(SB)/8, $0xffffffffffffffff
DATA signHigh<>+24(SB)/8, $0xffffffffffffffff
GLOBL signHigh<>(SB), RODATA|NOPTR, $32
DATA swapHigh<>+0(SB)/8, $0x0706050403020100
DATA swapHigh<>+8(SB)/8, $0x0f0e0d0c0b0a0908
DATA swapHigh<>+16(SB)/8, $0x0302010007060504
DATA swapHigh<>+24(SB)/8, $0x0b0a09080f0e0d0c
GLOBL swapHigh<>(SB), RODATA|NOPTR, $32
DATA signHighIm<>+0(SB)/8, $0x0000000100000001 // + + + + + - + -
DATA signHighIm<>+8(SB)/8, $0x0000000100000001
DATA signHighIm<>+16(SB)/8, $0xffffffff00000001
DATA signHighIm<>+24(SB)/8, $0xffffffff00000001
GLOBL signHighIm<>(SB), RODATA|NOPTR, $32

// PAIRS: the points s0 to s3 of Z become s0+s1, s0-s1, s2+s3, s2-s3.
#define PAIRS(Z, T) \
	VPSHUFD $0x44, Z, T \
	VPSHUFD $0xEE, Z, Z \
	VPSIGND signPairs<>+0(SB), Z, Z \
	VPADDD  T, Z, Z

// FFT4 is fft4 on the four points of Z.
#define FFT4(Z, T) \
	PAIRS(Z, T) \
	VPERMQ  $0xEE, Z, T \
	VPERMQ  $0x44, Z, Z \
	VPSHUFD $0xB4, T, T \
	VPSIGND signFFT4<>+0(SB), T, T \
	VPADDD  T, Z, Z

// FFT8 is fft8 on the points in Y10, Y11, with cos(pi/4) in every lane of Y0. Points 5 and 7 are twiddled in
// one CMUL whose second factor is Y1 = (c, -c). Y1, Y4, Y5, Y7 and Y9 are clobbered.
#define FFT8() \
	FFT4(Y10, Y9) \
	PAIRS(Y11, Y9) \
	VPSIGND signHigh<>+0(SB), Y0, Y1 \
	VMOVSHDUP Y11, Y5 \
	VMOVDQA Y11, Y4 \
	CMUL(Y4, Y5, Y0, Y1, VPADDQ, VPSUBQ, Y7, Y9) \
	VPBLENDD $0xCC, Y9, Y11, Y11 \
	VPERMQ  $0xEE, Y11, Y9 \
	VPERMQ  $0x44, Y11, Y11 \
	VPSIGND signHigh<>+0(SB), Y9, Y9 \
	VPADDD  Y9, Y11, Y9 \
	VPSHUFB swapHigh<>+0(SB), Y9, Y9 \
	VPSIGND signHighIm<>+0(SB), Y9, Y9 \
	VPSUBD  Y9, Y10, Y11 \
	VPADDD  Y9, Y10, Y10

// func fft8Asm(z *complex32, cos *int32)
TEXT ·fft8Asm(SB), NOSPLIT, $0-16
	MOVQ z+0(FP), DI
	MOVQ cos+8(FP), SI
	VPBROADCASTQ round<>+0(SB), Y15
	VPBROADCASTD 4(SI), Y0
	VMOVDQU (DI), Y10
	VMOVDQU 32(DI), Y11
	FFT8()
	VMOVDQU Y10, (DI)
	VMOVDQU Y11, 32(DI)
	VZEROUPPER
	RET

// func fft16Asm(z *complex32, cos *int32)
// The last stage is one pass of srCombineAsm whose first lane is untwiddled.
TEXT ·fft16Asm(SB), NOSPLIT, $0-16
	MOVQ z+0(FP), DI
	MOVQ cos+8(FP), SI
	VPBROADCASTQ round<>+0(SB), Y15
	VPBROADCASTQ negEven<>+0(SB), Y14
	VPBROADCASTD 8(SI), Y0
	VMOVDQU (DI), Y10
	VMOVDQU 32(DI), Y11
	FFT8()
	VMOVDQU 64(DI), Y2
	VMOVDQU 96(DI), Y3
	FFT4(Y2, Y9)
	FFT4(Y3, Y9)
	VMOVDQA Y2, Y12
	VMOVDQA Y3, Y13
	VPMOVZXDQ (SI), Y0
	VPSHUFD $0x1B, 4(SI), X1
	VPMOVZXDQ X1, Y1
	TWIDDLE(Y2, Y3)
	VPBLENDD $0x03, Y12, Y6, Y6
	VPBLENDD $0x03, Y13, Y7, Y7
	BUTTER((DI), 32(DI), 64(DI), 96(DI))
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
