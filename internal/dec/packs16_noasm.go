// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build noasm

package dec

// PackS16IsSIMD is false on the noasm build, recording that this file provides
// the scalar kernels. The root package asserts it against aac.SIMDEnabled
// (simd_kernels_test.go), so the public accessor cannot claim a kernel this
// package did not compile.
const PackS16IsSIMD = false

// packMonoS16 is the noasm dispatch: it calls the canonical scalar kernel directly.
func packMonoS16(b []byte, ch []int32) { packMonoS16Scalar(b, ch) }

// packStereoS16 is the noasm dispatch: it calls the canonical scalar kernel directly.
func packStereoS16(b []byte, l, r []int32) { packStereoS16Scalar(b, l, r) }
