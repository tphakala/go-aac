// SPDX-License-Identifier: LGPL-2.1-or-later

// Package mdct implements the forward MDCT used by the AAC encoder,
// numerically equivalent to FFmpeg's AV_TX_FLOAT_MDCT (libavutil/tx
// @ d09d5afc3a). Internals are float64 for headroom; the API is float32.
package mdct

import (
	"math"
	"math/bits"

	"github.com/tphakala/go-aac/internal/fmath"
)

// fft is an iterative radix-2 decimation-in-time forward DFT (negative
// exponent) for power-of-two sizes. It is this port's own transform, not a
// transcription: the C calls a split-radix codelet at this point (s->fn[0],
// tx_template.c:1298 @ d09d5afc3a).
type fft struct {
	n          int
	rev        []int32   // bit-reversal permutation, the order of transform's input
	twRe, twIm []float64 // one contiguous run per stage, see twiddles
}

// twiddles returns exp(-pi*i*j/span) for j in [0, span), the twiddles of the
// stage that joins halves of span elements. The run of a span starts at index
// span, which leaves index 0 unused but keeps every run the AVX stage loads four
// at a time on a 32-byte boundary. A 1024-point MDCT measured 2.7% faster that
// way on a Kaby Lake core than with the runs packed from index 0.
func (f *fft) twiddles(span int) (re, im []float64) {
	return f.twRe[span : 2*span], f.twIm[span : 2*span]
}

func newFFT(n int) *fft {
	f := &fft{n: n, rev: make([]int32, n), twRe: make([]float64, n), twIm: make([]float64, n)}
	shift := 32 - bits.TrailingZeros(uint(n))
	for i := range f.rev {
		f.rev[i] = int32(bits.Reverse32(uint32(i)) >> shift)
	}
	for span := 1; span < n; span <<= 1 {
		re, im := f.twiddles(span)
		for j := range re {
			a := math.Pi * float64(j) / float64(span)
			re[j], im[j] = fmath.Cos(a), -fmath.Sin(a)
		}
	}
	return f
}

// transform computes X[k] = sum x[j] * exp(-2*pi*i*j*k/n) in place. The input is
// in bit-reversed order, x[j] at index rev[j], and the output in natural order.
//
// The re-slice panics on a buffer without the capacity, where
// f64.ButterflyComplexStage would silently skip the blocks that do not fit.
func (f *fft) transform(re, im []float64) {
	re, im = re[:f.n], im[:f.n]
	for span := 1; span < f.n; span <<= 1 {
		twRe, twIm := f.twiddles(span)
		fftStage(re, im, span, twRe, twIm)
	}
}

// fftStageScalar applies one radix-2 stage in place to every block of 2*span
// elements. len(re) and len(im) are the same multiple of 2*span; twRe and twIm
// hold span elements each. It is the canonical stage: fftStage
// (fftstage_simd.go, fftstage_noasm.go) dispatches to it or to a bit-identical
// SIMD primitive.
func fftStageScalar(re, im []float64, span int, twRe, twIm []float64) {
	im = im[:len(re)]
	twIm = twIm[:len(twRe)]
	for base := 0; base < len(re); base += 2 * span {
		for j, wr := range twRe {
			wi := twIm[j]
			i0, i1 := base+j, base+j+span
			tr := float64(re[i1]*wr) - float64(im[i1]*wi) // no FMA
			ti := float64(re[i1]*wi) + float64(im[i1]*wr) // no FMA
			re[i1], im[i1] = re[i0]-tr, im[i0]-ti
			re[i0], im[i0] = re[i0]+tr, im[i0]+ti
		}
	}
}
