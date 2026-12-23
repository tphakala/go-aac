// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm

package dsp

import "github.com/tphakala/simd/f32"

// MaxAbsIsSIMD is true on the default build, recording that this file provides
// the SIMD kernel. The root package asserts it against aac.SIMDEnabled
// (simd_kernels_test.go), so the public accessor cannot claim a kernel this
// package did not compile.
const MaxAbsIsSIMD = true

// MaxAbs is the default dispatch: the largest magnitude in x through f32.MaxAbs
// (NEON on arm64, AVX or SSE on amd64, pure Go elsewhere). Equal to maxAbsScalar
// for finite input; NaN handling differs per backend, and the encoder rejects
// non-finite PCM before this point. On amd64 the call moves a stack-allocated x
// to the heap (tphakala/simd#326), so pass only memory that is already there.
func MaxAbs(x []float32) float32 { return f32.MaxAbs(x) }
