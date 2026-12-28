// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm

package fdsp

import "github.com/tphakala/simd/i32"

// VectorFmulWindowIsSIMD is true on the default build, recording that this file
// provides the SIMD kernel. The root package asserts it against aac.SIMDEnabled
// (simd_kernels_test.go), so the public accessor cannot claim a kernel this
// package did not compile.
const VectorFmulWindowIsSIMD = true

// VectorFmulWindow is the default dispatch: the overlap-add of
// vectorFmulWindowScalar through i32.WindowOverlapAddQ31 (AVX2 on amd64, NEON on
// arm64, pure Go elsewhere), which gives the same bits for every int32 input and
// takes n from the length of the window. The lengths of the slices are those stated
// there, and dst must not overlap src0, src1 or win.
func VectorFmulWindow(dst, src0, src1, win []int32, n int) {
	i32.WindowOverlapAddQ31(dst, src0, src1, win[:2*n])
}
