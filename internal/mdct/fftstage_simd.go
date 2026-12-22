// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm

package mdct

import "github.com/tphakala/simd/f64"

// FFTStageIsSIMD is true on the default build, recording that this file
// provides the SIMD kernel. The root package asserts it against aac.SIMDEnabled
// (simd_kernels_test.go), so the public accessor cannot claim a kernel this
// package did not compile.
const FFTStageIsSIMD = true

// fftStage is the default dispatch: it maps the stage onto
// f64.ButterflyComplexStage (AVX or SSE2 on amd64, NEON on arm64, pure Go
// elsewhere), which rounds each product before the add or subtract (never an
// FMA) on every path and so is bit-identical to fftStageScalar.
//
// f64.ButterflyComplex, f64.ButterflyComplexStage4 and f64.FFTPlan must not
// replace it: they fuse on their vector paths. No golden would notice, as
// fftstage_equiv_test.go explains, and that test notices one only when it is
// called from fftStage or fft.transform.
func fftStage(re, im []float64, span int, twRe, twIm []float64) {
	f64.ButterflyComplexStage(re, im, span, twRe, twIm)
}
