// SPDX-License-Identifier: LGPL-2.1-or-later

package coder

import (
	"github.com/tphakala/go-aac/internal/dsp"
	"github.com/tphakala/go-aac/internal/fmath"
	"github.com/tphakala/go-aac/internal/tables"
)

// The section tables hold the coded length (codeword plus sign bits) of one
// coefficient group in every codebook of its dimension at once, packed as
// 16-bit counters so that one add counts for up to four codebooks. A band has at
// most 96 coefficients, so no counter passes 48*17 bits and the packed sums
// cannot carry into each other.
//
// Coefficients are quantized once, signed, to -16..16. Clamping that value to a
// smaller codebook's maximum gives what quantizing for that codebook gives.
var (
	sectionPairBits [33 * 33][2]uint64    // (q0+16)*33+q1+16: books 5..8 | books 9..11, escape count
	sectionQuadBits [5 * 5 * 5 * 5]uint64 // base-5 digits clamp(q)+2: books 1..4
)

func init() {
	for a := -16; a <= 16; a++ {
		for b := -16; b <= 16; b++ {
			e := &sectionPairBits[(a+16)*33+b+16]
			for i := range 4 {
				e[0] |= sectionGroupBits(5+i, a, b) << (16 * i)
			}
			for i := range 3 {
				e[1] |= sectionGroupBits(9+i, a, b) << (16 * i)
			}
			e[1] |= uint64(max(a, -a)/16+max(b, -b)/16) << 48
		}
	}
	for i := range sectionQuadBits {
		for j := range 4 {
			sectionQuadBits[i] |= sectionGroupBits(1+j, i/125-2, i/25%5-2, i/5%5-2, i%5-2) << (16 * j)
		}
	}
}

// sectionGroupBits returns the codeword length plus sign bits of one group of
// signed quantized coefficients in codebook cb, without escapes.
func sectionGroupBits(cb int, qcoefs ...int) uint64 {
	maxval, rng := int(tables.CBMaxval[cb]), int(tables.CBRange[cb])
	curidx, signs := 0, 0
	for _, v := range qcoefs {
		v = clip(v, -maxval, maxval)
		if !cbDescriptors[cb].unsigned {
			curidx = curidx*rng + v + maxval
			continue
		}
		curidx = curidx*rng + max(v, -v)
		if v != 0 {
			signs++
		}
	}
	return uint64(int(tables.SpectralBits[cb-1][curidx]) + signs)
}

// sectionBits adds to n[cb] the exact spectral bit count of one band for every
// codebook cb from startcb to 11 (entries below startcb are unspecified). It
// stands in for one quantize_band_cost_bits call per codebook
// (aacenc_quantization.h:52, called from aaccoder_trellis.h:126 @ d09d5afc3a):
// at lambda 0 that call returns the bit count of
// quantize_and_encode_band_cost_template and nothing else. The band is a
// multiple of four wide, as every swb width is, and at most 96.
func (c *Coder) sectionBits(n *[CBTotAll]int, in, scaled []float32, scaleIdx, startcb int) {
	qIdx := tables.PowSF2Zero - scaleIdx + ScaleOnePos - ScaleDiv512
	qcoefs := c.qcoefs[:len(in)]
	dsp.QuantizeBands(qcoefs, in, scaled, true, 16, tables.Pow34SF[qIdx], RoundStandard)
	if startcb <= 4 {
		var sum uint64
		for i := 0; i+4 <= len(qcoefs); i += 4 {
			curidx := 0
			for _, qv := range qcoefs[i : i+4] {
				curidx = curidx*5 + clip(int(qv), -2, 2) + 2
			}
			sum += sectionQuadBits[curidx]
		}
		for i := range 4 {
			n[1+i] += int(sum >> (16 * i) & 0xffff)
		}
	}
	var lo, hi uint64
	for i := 0; i+2 <= len(qcoefs); i += 2 {
		qSeg := qcoefs[i : i+2]
		e := &sectionPairBits[(int(qSeg[0])+16)*33+int(qSeg[1])+16]
		lo += e[0]
		hi += e[1]
	}
	for i := range 4 {
		n[5+i] += int(lo >> (16 * i) & 0xffff)
	}
	for i := range 3 {
		n[9+i] += int(hi >> (16 * i) & 0xffff)
	}
	if hi>>48 == 0 {
		return
	}
	q := tables.Pow2SF[qIdx]
	clippedEscape := 165140.0 * tables.Pow2SF[tables.PowSF2Zero+scaleIdx-ScaleOnePos+ScaleDiv512]
	for i, qv := range qcoefs {
		if qv != 16 && qv != -16 {
			continue
		}
		if t := fmath.Absf(in[i]); t >= clippedEscape {
			n[EscBT] += 21
		} else {
			cq := clip(quant(t, q, RoundStandard), 0, (1<<13)-1)
			n[EscBT] += log2i(cq)*2 - 4 + 1
		}
	}
}
