// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm && (amd64 || arm64)

package tx

// The kernels are the two rotations of the inverse MDCT and its FFT: srCombine and
// the leaves fft8 and fft16, with fft4 inside them. They are AVX2 in imdct_amd64.s and
// NEON in imdct_arm64.s, take the tables as FFmpeg lays them out, form the same wrapping
// 64-bit sums as cmul and round once, so each writes the bits of the scalar code it
// replaces. TestIMDCTKernelsMatchScalar, TestIMDCTStagesMatchScalar and FuzzIMDCTEquiv
// gate them.

// srCombineAsm is srCombine: z has 8n points and cos, the table of that
// length, 2n+1 entries. n is a multiple of 2.
//
//go:noescape
func srCombineAsm(z *complex32, cos *int32, n int)

// fft8Asm is fft8 over the 8 points of z. cos is ff_tx_tab_8, 3 entries.
//
//go:noescape
func fft8Asm(z *complex32, cos *int32)

// fft16Asm is fft16 over the 16 points of z. cos is ff_tx_tab_16, 5 entries.
//
//go:noescape
func fft16Asm(z *complex32, cos *int32)

// imdctPreAsm is IMDCT.preRotate:
// z[i] = cmul(src[2*half-1-m[i]], src[m[i]], exp[i]) for i < half, a multiple of 4.
// Every m[i] is in [0, 2*half).
//
//go:noescape
func imdctPreAsm(z *complex32, src, m *int32, exp *complex32, half int)

// imdctPostAsm is IMDCT.postRotate. It reads 2*quarter points of z
// and exp and writes them to dst as 4*quarter int32 values. quarter is a multiple
// of 4, and dst must not overlap z.
//
//go:noescape
func imdctPostAsm(dst *int32, z, exp *complex32, quarter int)
