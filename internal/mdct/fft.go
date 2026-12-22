// SPDX-License-Identifier: LGPL-2.1-or-later

// Package mdct implements the forward MDCT used by the AAC encoder,
// numerically equivalent to FFmpeg's AV_TX_FLOAT_MDCT (libavutil/tx
// @ d09d5afc3a). Internals are float64 for headroom; the API is float32.
//
// The butterfly stage of the FFT is a per-build dispatch point: the default
// build maps it onto f64.ButterflyComplexStage, while a -tags noasm build calls
// the canonical fftStageScalar defined here. Both produce the same bits; the
// scalar stays canonical.
package mdct

import (
	"math"

	"github.com/tphakala/go-aac/internal/fmath"
)

// fft is an iterative radix-2 decimation-in-time forward DFT (negative
// exponent) for power-of-two sizes. It is this port's own transform, not a
// transcription: the C calls a split-radix codelet at this point (s->fn[0],
// tx_template.c:1298 @ d09d5afc3a).
//
// rev is the bit-reversal permutation. transform does not apply it, the caller
// writes its input through it (see transform).
//
// twRe and twIm hold one contiguous run of twiddles per stage. The stage that
// joins halves of span elements uses exp(-pi*i*j/span) for j in [0, span),
// stored at [span-1 : 2*span-1], so the spans 1, 2, 4, ..., n/2 fill n-1
// entries. twIm holds -sin.
type fft struct {
	n          int
	rev        []int32
	twRe, twIm []float64
}

func newFFT(n int) *fft {
	f := &fft{n: n, rev: make([]int32, n), twRe: make([]float64, n-1), twIm: make([]float64, n-1)}
	for i := range n {
		r := 0
		for b := 1; b < n; b <<= 1 {
			r <<= 1
			if i&b != 0 {
				r |= 1
			}
		}
		f.rev[i] = int32(r)
	}
	for span := 1; span < n; span <<= 1 {
		re, im := f.twRe[span-1:2*span-1], f.twIm[span-1:2*span-1]
		for j := range re {
			a := 2 * math.Pi * float64(j) / float64(2*span)
			re[j], im[j] = fmath.Cos(a), -fmath.Sin(a)
		}
	}
	return f
}

// transform computes X[k] = sum x[j] * exp(-2*pi*i*j*k/n) in place.
//
// The input is in bit-reversed order, x[j] at index rev[j], and the output is
// in natural order. MDCT.Transform writes its fold straight to those indices,
// as ff_tx_mdct_fwd does through sub_map; a separate reordering pass here would
// be a second walk over the data that the C does not have.
//
// The re-slices fix every length fftStage sees, which matters because
// f64.ButterflyComplexStage does nothing at all when a twiddle slice is short.
func (f *fft) transform(re, im []float64) {
	re, im = re[:f.n], im[:f.n]
	for span := 1; span < f.n; span <<= 1 {
		fftStage(re, im, span, f.twRe[span-1:2*span-1], f.twIm[span-1:2*span-1])
	}
}

// fftStageScalar applies one radix-2 stage: in every block of 2*span elements
// it multiplies element j of the second half by twiddle j, then writes the sum
// to element j of the first half and the difference to element j of the second.
// len(re) and len(im) are the same multiple of 2*span; twRe and twIm hold span
// elements each.
//
// It is the canonical stage: the -tags noasm build runs it and
// fftstage_equiv_test.go gates the SIMD one against it bit for bit. All four
// products round to float64 before the subtract and the add, so neither path
// may fuse them.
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
