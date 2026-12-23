// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build noasm

package dsp

// MaxAbsIsSIMD is false on the noasm build, recording that this file provides
// the scalar kernel. The root package asserts it against aac.SIMDEnabled
// (simd_kernels_test.go), so the public accessor cannot claim a kernel this
// package did not compile.
const MaxAbsIsSIMD = false

// MaxAbs is the noasm dispatch: it calls the canonical scalar kernel directly.
func MaxAbs(x []float32) float32 { return maxAbsScalar(x) }
