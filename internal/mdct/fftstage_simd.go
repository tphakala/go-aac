// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm

package mdct

// Vendoring boundary: github.com/tphakala/simd holds only truly generic math
// primitives (here, f64.ButterflyComplexStage, a whole radix-2 stage over
// split-complex data). The MDCT fold, the rotation, the bit-reversal order and
// the twiddle layout stay in this package.

import "github.com/tphakala/simd/f64"

// FFTStageIsSIMD is true on the default build, recording that this file
// provides the SIMD kernel. The root package asserts it against aac.SIMDEnabled
// (simd_kernels_test.go), so the public accessor cannot claim a kernel this
// package did not compile.
const FFTStageIsSIMD = true

// fftStage is the default dispatch: it maps the stage onto
// f64.ButterflyComplexStage (AVX on amd64 with an SSE2 path below it, NEON on
// arm64, bit-identical pure Go elsewhere). Its output is bit-identical to
// fftStageScalar, signed zeros and subnormals included: the primitive rounds
// the same four products separately, never fuses, and adds and subtracts in the
// same operand order. Only NaN payload bits are outside that contract, and they
// never reach this call: the public encoder rejects non-finite PCM (#18).
//
// The faster relatives in the same package are not usable here. The per-block
// f64.ButterflyComplex, the radix-4 f64.ButterflyComplexStage4 and f64.FFTPlan
// built on it all fuse multiply-adds on their vector paths, so their low bits
// depend on the CPU. That error is far below float32 resolution, so it passes
// the MDCT goldens and the encoder's byte goldens; only
// fftstage_equiv_test.go sees it.
func fftStage(re, im []float64, span int, twRe, twIm []float64) {
	f64.ButterflyComplexStage(re, im, span, twRe, twIm)
}
