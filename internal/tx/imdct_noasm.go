// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build noasm

package tx

// IMDCTIsSIMD records whether this build compiled the inverse MDCT kernel dispatch
// (imdct_amd64.go, imdct_arm64.go, and imdct_other.go where there is no kernel).
// The root package asserts it against aac.SIMDEnabled (simd_kernels_test.go).
const IMDCTIsSIMD = false
