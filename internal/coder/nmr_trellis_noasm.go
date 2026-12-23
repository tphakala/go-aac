// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build noasm

package coder

// NMRTrellisIsSIMD is false on the noasm build: nmrTrellisFwd always runs its
// scalar loop (nmr_trellis_other.go). The root package asserts it against
// aac.SIMDEnabled (simd_kernels_test.go).
const NMRTrellisIsSIMD = false
