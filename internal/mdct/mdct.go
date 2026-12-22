// SPDX-License-Identifier: LGPL-2.1-or-later
package mdct

import (
	"math"

	"github.com/tphakala/go-aac/internal/fmath"
)

// MDCT computes a forward MDCT with n output coefficients from 2n inputs:
//
//	X[k] = scale * sum_{j=0}^{2n-1} x[j] * cos(pi/n * (j + 0.5 + n/2) * (k + 0.5))
//
// Mirrors libavutil/tx_template.c:ff_tx_mdct_fwd and ff_tx_mdct_gen_exp
// @ d09d5afc3a (fold 2n reals into n/2 complex points in the FFT's input
// order, n/2-point forward FFT, post-rotation; sqrt(scale) folded into the
// twiddles twice).
type MDCT struct {
	n            int
	fft          *fft
	expRe, expIm []float64
	zre, zim     []float64
}

// New returns an MDCT producing n coefficients from 2n input samples with
// output scale factor scale.
//
// n must be a positive power of two divisible by 4: the FFT's bit-reversal
// assumes a power-of-two length and Transform's second loop steps over n/4
// index pairs. An invalid n would not panic, it would quietly produce wrong
// coefficients, so it is rejected here. AAC uses 1024 and 128.
//
// Transform writes through the per-instance scratch buffers, so an *MDCT must
// not be shared across goroutines without external synchronization. The encoder
// gives each channel its own.
func New(n int, scale float64) *MDCT {
	if n <= 0 || n%4 != 0 || n&(n-1) != 0 {
		panic("mdct: n must be a positive power of two divisible by 4")
	}
	m := &MDCT{
		n:     n,
		fft:   newFFT(n / 2),
		expRe: make([]float64, n/2),
		expIm: make([]float64, n/2),
		zre:   make([]float64, n/2),
		zim:   make([]float64, n/2),
	}
	s := math.Sqrt(math.Abs(scale))
	for i := range n / 2 {
		a := math.Pi * (float64(i) + 0.125) / float64(n)
		m.expRe[i] = fmath.Cos(a) * s
		m.expIm[i] = fmath.Sin(a) * s
	}
	return m
}

// Transform writes n coefficients to dst from 2n samples in src.
//
// Both slices are re-sliced to their exact length first, so a buffer without
// the capacity for it fails here rather than part-way through, leaving dst half
// written.
//
// The body follows ff_tx_mdct_fwd (tx_template.c:1273-1310 @ d09d5afc3a) loop
// by loop. The first loop writes each folded point to its reordered index
// (z[sub_map[i]] in the C, "Folding and pre-reindexing"). The permutation itself
// differs, because it belongs to the FFT: split-radix order in the C,
// bit-reversed order here. The scratch and twiddle slices are held in locals,
// which spares a reload through m on every element.
func (m *MDCT) Transform(dst, src []float32) {
	n := m.n
	dst = dst[:n]
	src = src[:2*n]
	len2, len4, len3 := n/2, n/4, 3*(n/2)
	zre, zim := m.zre[:len2], m.zim[:len2]
	expRe, expIm := m.expRe[:len2], m.expIm[:len2]
	for i, idx := range m.fft.rev[:len2] { // Folding and pre-reindexing
		k := 2 * i
		var tre, tim float64
		if k < len2 {
			tre = float64(-src[len2+k]) + float64(src[len2-1-k])
			tim = float64(-src[len3+k]) - float64(src[len3-1-k])
		} else {
			tre = float64(-src[len2+k]) - float64(src[5*len2-1-k])
			tim = float64(src[k-len2]) - float64(src[len3-1-k])
		}
		er, ei := expRe[i], expIm[i]
		zim[idx] = float64(tre*er) - float64(tim*ei) // no FMA
		zre[idx] = float64(tre*ei) + float64(tim*er) // no FMA
	}
	m.fft.transform(zre, zim)
	for i := range len4 {
		i0, i1 := len4+i, len4-i-1
		z0r, z0i, e0r, e0i := zre[i0], zim[i0], expRe[i0], expIm[i0]
		z1r, z1i, e1r, e1i := zre[i1], zim[i1], expRe[i1], expIm[i1]
		dst[2*i1+1] = float32(float64(z0r*e0i) - float64(z0i*e0r)) // no FMA
		dst[2*i0] = float32(float64(z0r*e0r) + float64(z0i*e0i))   // no FMA
		dst[2*i0+1] = float32(float64(z1r*e1i) - float64(z1i*e1r)) // no FMA
		dst[2*i1] = float32(float64(z1r*e1r) + float64(z1i*e1i))   // no FMA
	}
}
