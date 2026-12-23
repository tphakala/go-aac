// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm

package coder

// NMRTrellisIsSIMD is true on the default build, recording that this package
// compiled the SIMD trellis dispatch (nmr_trellis_amd64.go, nmr_trellis_arm64.go,
// and the portable fallback nmr_trellis_other.go on other architectures). The
// root package asserts it against aac.SIMDEnabled (simd_kernels_test.go).
const NMRTrellisIsSIMD = true
