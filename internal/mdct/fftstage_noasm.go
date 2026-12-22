// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build noasm

package mdct

// FFTStageIsSIMD is false on the noasm build, recording that this file
// provides the scalar kernel. The root package asserts it against
// aac.SIMDEnabled (simd_kernels_test.go), so the public accessor cannot claim a
// kernel this package did not compile.
const FFTStageIsSIMD = false

// fftStage is the noasm dispatch: it calls the canonical scalar stage directly.
// The default build uses f64.ButterflyComplexStage (fftstage_simd.go) instead,
// which produces the same bits.
func fftStage(re, im []float64, span int, twRe, twIm []float64) {
	fftStageScalar(re, im, span, twRe, twIm)
}
