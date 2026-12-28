// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build noasm

package fdsp

// VectorFmulWindowIsSIMD is false on the noasm build, recording that this file
// provides the scalar kernel. The root package asserts it against
// aac.SIMDEnabled (simd_kernels_test.go), so the public accessor cannot claim a
// kernel this package did not compile.
const VectorFmulWindowIsSIMD = false

// VectorFmulWindow is the noasm dispatch: it calls the canonical scalar kernel
// directly.
func VectorFmulWindow(dst, src0, src1, win []int32, n int) {
	vectorFmulWindowScalar(dst, src0, src1, win, n)
}
