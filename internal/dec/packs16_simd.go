// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm

package dec

import "github.com/tphakala/simd/i32"

// PackS16IsSIMD is true on the default build, recording that this file provides
// the SIMD kernels. The root package asserts it against aac.SIMDEnabled
// (simd_kernels_test.go), so the public accessor cannot claim a kernel this
// package did not compile.
const PackS16IsSIMD = true

// s16Shift is the shift of s16: (v + 256) >> 9, limited to int16.
const s16Shift = 9

// packMonoS16 is the default dispatch of packMonoS16Scalar through
// i32.PackInt16LESaturate (AVX2 on amd64, NEON on arm64, pure Go elsewhere), which
// rounds and limits like s16 for every int32. b has the length stated there.
func packMonoS16(b []byte, ch []int32) { i32.PackInt16LESaturate(b, ch, s16Shift) }

// packStereoS16 is the default dispatch of packStereoS16Scalar, likewise through
// i32.Interleave2Int16LESaturate.
func packStereoS16(b []byte, l, r []int32) { i32.Interleave2Int16LESaturate(b, l, r, s16Shift) }
