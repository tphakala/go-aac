// SPDX-License-Identifier: LGPL-2.1-or-later

package coder

import (
	mbits "math/bits"

	"github.com/tphakala/go-aac/internal/bits"
	"github.com/tphakala/go-aac/internal/dsp"
	"github.com/tphakala/go-aac/internal/fmath"
	"github.com/tphakala/go-aac/internal/tables"
)

// Coder holds the scratch state shared by the quantizer search, the
// sectioning trellis and the quantize-and-encode core: the pow34-scaled
// coefficients, the integer quantization scratch, the memoization cache and
// the trellis path matrix. Mirrors the coder-owned fields of AACEncContext
// (libavcodec/aacenc.h @ d09d5afc3a: scoefs, qcoefs,
// quantize_band_cost_cache) plus the C stack scratch of
// codebook_trellis_rate, preallocated here so the encode path performs no
// steady-state allocations (docs/go-design.md allocation policy).
type Coder struct {
	scoefs     [1024]float32
	qcoefs     [96]int32
	curve      curveScratch
	path       [121][CBTotAll]trellisPath
	stackRun   [120]int
	stackCB    [120]int
	lpcScratch [1024]float64 // ff_lpc windowed_samples scratch (TNS)
	// Cache memoizes band costs for the two-loop and fast coders, which need it
	// set. The NMR coder does not use it.
	Cache *BandCostCache
	// RandomState is the deterministic PNS noise LFSR, seeded with
	// 0x1f2e3d4c at init (aacenc.c:1640 @ d09d5afc3a).
	RandomState int32
}

// BandCostCache is the memo of quantizeBandCostCached, about 512 KiB. An entry is
// valid only while its stamp equals generation. The stamp lives here and never
// restarts, so a cache kept across encoder Resets cannot serve an entry from an
// earlier stream.
type BandCostCache struct {
	generation uint16
	entries    [256][128]cacheEntry
}

// cacheEntry mirrors AACQuantizeBandCostCacheEntry (libavcodec/aacenc.h
// @ d09d5afc3a).
type cacheEntry struct {
	rd         float32
	energy     float32
	bits       int32
	cb         int8
	rtz        int8
	generation uint16
}

// CacheInit invalidates the quantize-band-cost cache by bumping the
// generation stamp. Mirrors aacenc.c:ff_quantize_band_cost_cache_init
// @ d09d5afc3a. Must be called per channel per search iteration
// (docs/porting-guide.md pitfall 6).
func (c *Coder) CacheInit() {
	m := c.Cache
	m.generation++
	if m.generation == 0 { // wrapped: stamps from 65535 calls ago would match again
		clear(m.entries[:])
		m.generation = 1
	}
}

// cbInfo describes one codebook class for the table-driven quantize core,
// replacing the nine QUANTIZE_AND_ENCODE_BAND_COST_FUNC macro
// specializations of aaccoder.c @ d09d5afc3a (docs/go-design.md idiom map).
type cbInfo struct {
	zeroLike bool // BT_ZERO, BT_NOISE or BT_STEREO: nothing is coded
	unsigned bool // BT_UNSIGNED: magnitude codebook plus sign bits
	pair     bool // BT_PAIR: dimension 2 instead of 4
	escape   bool // BT_ESC: codebook 11 escape sequences
}

// cbDescriptors is indexed by band type and mirrors
// quantize_and_encode_band_cost_arr (aaccoder.c:228 @ d09d5afc3a):
// 0 ZERO, 1-2 SQUAD, 3-4 UQUAD, 5-6 SPAIR, 7-10 UPAIR, 11 ESC,
// 12 unused (RESERVED_BT), 13 NOISE, 14-15 STEREO (intensity).
var cbDescriptors = [16]cbInfo{
	0:  {zeroLike: true},
	1:  {},
	2:  {},
	3:  {unsigned: true},
	4:  {unsigned: true},
	5:  {pair: true},
	6:  {pair: true},
	7:  {unsigned: true, pair: true},
	8:  {unsigned: true, pair: true},
	9:  {unsigned: true, pair: true},
	10: {unsigned: true, pair: true},
	11: {unsigned: true, pair: true, escape: true},
	12: {zeroLike: true}, // never a band type; mirrors _NONE (av_assert0)
	13: {zeroLike: true},
	14: {zeroLike: true},
	15: {zeroLike: true},
}

// quant quantizes one coefficient magnitude, returning the absolute value
// of the quantized coefficient. Mirrors aacenc_utils.h:quant @ d09d5afc3a, but
// returns 1<<13 for every larger value: callers clip to one less, and a very
// loud coefficient is past the range of int, where the result of the conversion
// depends on the architecture.
func quant(coef, q, rounding float32) int {
	a := coef * q
	return int(min(fmath.Sqrt32(a*fmath.Sqrt32(a))+rounding, 1<<13))
}

// escapeCost returns the dequantized magnitude and the escape bits of a codebook 11
// coefficient of magnitude t, codeword and sign excluded: the BT_ESC arm of
// quantize_and_encode_band_cost_template (aaccoder.c:75 @ d09d5afc3a) at standard rounding.
// clipped is 165140 * iq.
func escapeCost(t, iq, q, clipped float32) (quantized float32, nbits int) {
	if t >= clipped {
		return clipped, 21
	}
	cq := clip(quant(t, q, RoundStandard), 0, (1<<13)-1)
	return float32(tables.Pow43[cq] * iq), log2i(cq)*2 - 4 + 1
}

// log2i is FFmpeg's av_log2: floor(log2(v)) with log2i(0) == 0.
func log2i(v int) int {
	if v == 0 {
		return 0
	}
	return mbits.Len32(uint32(v)) - 1
}

func clip(v, lo, hi int) int { return fmath.Clipi(v, lo, hi) }

// quantizeAndEncodeBandCost quantizes in with scalefactor index scaleIdx and
// codebook cb, returning the rate-distortion cost. When scaled is nil the pow34
// spectrum is computed into the Coder scratch. resBits/energy receive the exact
// spectral bit count and quantized energy when non-nil. For codebooks 1 to 11 the
// function returns uplim as soon as the cost reaches it, with the rest of the
// band not costed and resBits and energy left unset.
// Mirrors the cost half of aaccoder.c:quantize_and_encode_band_cost_template
// @ d09d5afc3a (aaccoder.c:75-193), with the nine QUANTIZE_AND_ENCODE_BAND_COST_FUNC
// macro specializations folded into one table-driven body per
// docs/go-design.md. The C also writes the band when pb is set and stores the
// dequantized coefficients when out is set: QuantizeAndEncodeBand does the
// former, and nothing in this port needs the latter.
// Splitting it would break the line-by-line mapping to the pinned source,
// hence the complexity waivers.
//
//nolint:gocognit,gocyclo // faithful port of a single C function, see above
func (c *Coder) quantizeAndEncodeBandCost(in, scaled []float32,
	scaleIdx, cb int, lambda, uplim float32, resBits *int, energy *float32,
	rounding float32) float32 {
	size := len(in)
	var cost, qenergy float32
	d := cbDescriptors[cb]
	totBits := 0

	if d.zeroLike {
		for i := range size {
			t := float32(in[i] * in[i]) // no cross-statement FMA
			cost += t
		}
		if resBits != nil {
			*resBits = 0
		}
		if energy != nil {
			*energy = qenergy
		}
		return cost * lambda
	}
	// The C reads these before the branch above. The scalefactor of a noise or
	// intensity band can be outside the tables (-100 and -155 at the lowest),
	// where the C gets a value it never uses and Go would panic.
	qIdx := tables.PowSF2Zero - scaleIdx + ScaleOnePos - ScaleDiv512
	q := tables.Pow2SF[qIdx]
	q34 := tables.Pow34SF[qIdx]
	iq := tables.Pow2SF[tables.PowSF2Zero+scaleIdx-ScaleOnePos+ScaleDiv512]
	clippedEscape := 165140.0 * iq
	if scaled == nil {
		dsp.AbsPow34(c.scoefs[:size], in)
		scaled = c.scoefs[:size]
	}
	dsp.QuantizeBands(c.qcoefs[:size], in, scaled, !d.unsigned,
		int(tables.CBMaxval[cb]), q34, rounding)
	off := 0
	if !d.unsigned {
		off = int(tables.CBMaxval[cb])
	}
	sb := tables.SpectralBits[cb-1]
	cv := tables.CodebookVectors[cb-1]
	rng := int(tables.CBRange[cb])
	// size <= 96 always (the widest SwbSize1024 entry is 96), so c.qcoefs[:size]
	// never panics.
	qcoefs := c.qcoefs[:size]
	// This is the hot path of the two-loop and fast searches. bandCostAsm returns the same
	// cost, bit count, energy and early exit as the scalar loop below, which
	// stays the reference: a change to the loop is mirrored in bandcost_*.s. The
	// kernel needs a band whose width is a multiple of four, as every swb width is.
	if bandCostKernelOK && size >= bandCostMinSize && size <= bandCostMaxSize && size&3 == 0 {
		cost, qenergy, nbits, exited := bandCostAsm(in, qcoefs, sb, cv, &tables.Pow43, rng, off, bandCostFlagTable[cb], iq, q, rounding, clippedEscape, lambda, uplim)
		if exited {
			return uplim
		}
		if resBits != nil {
			*resBits = nbits
		}
		if energy != nil {
			*energy = qenergy
		}
		return cost
	}
	// Specialize the coefficient loop by codebook dimension, chosen once by
	// d.pair (BT_PAIR in the C). dim is 2 for pair codebooks and 4 for quad
	// codebooks and is constant per call; keeping it a runtime value in the
	// folded body forced a compare and branch per coefficient and blocked the
	// inner-loop unroll. The two bodies mirror the C's per-specialization
	// axes: BT_PAIR selects dim, BT_UNSIGNED selects the inner body, BT_ESC
	// guards the escape. BT_ESC is only ever set together with BT_PAIR in the
	// C (ESC/ESC_RTZ set BT_PAIR; SQUAD/UQUAD are the only quads and set
	// neither), so the escape branch lives only in the dim==2 body.
	if d.pair {
		// i+2 <= size enumerates the identical i as i < size: every
		// scalefactor-band width in SwbSize1024/SwbSize128 is a multiple of 4
		// (all 764 values verified), so size % 2 == 0. The C loop relies on the
		// same invariant. inSeg/qSeg are exact dim-length views of in and qcoefs
		// for this coefficient chunk: they cost one slice bounds check each and
		// let every inSeg[j]/qSeg[j] load run unchecked (a strided i+j index is
		// not provable to the bounds checker, but a length-2 slice is).
		for i := 0; i+2 <= size; i += 2 {
			inSeg := in[i : i+2]
			qSeg := qcoefs[i : i+2]
			curidx := 0
			for j := range 2 {
				curidx *= rng
				curidx += int(qSeg[j]) + off
			}
			curbits := int(sb[curidx])
			vec := cv[curidx*2 : curidx*2+2]
			var rd float32
			if d.unsigned {
				for j := range 2 {
					t := fmath.Absf(inSeg[j])
					var quantized float32
					if d.escape && vec[j] == 64.0 {
						if t >= clippedEscape {
							quantized = clippedEscape
							curbits += 21
						} else {
							cq := clip(quant(t, q, rounding), 0, (1<<13)-1)
							quantized = float32(tables.Pow43[cq] * iq)
							curbits += log2i(cq)*2 - 4 + 1
						}
					} else {
						quantized = float32(vec[j] * iq) // no FMA into di below
					}
					di := t - quantized
					if vec[j] != 0.0 {
						curbits++
					}
					t2 := float32(quantized * quantized) // no cross-statement FMA
					qenergy += t2
					t3 := float32(di * di)
					rd += t3
				}
			} else {
				for j := range 2 {
					quantized := float32(vec[j] * iq)    // no FMA into di below
					t2 := float32(quantized * quantized) // no cross-statement FMA
					qenergy += t2
					di := inSeg[j] - quantized
					t3 := float32(di * di)
					rd += t3
				}
			}
			tc := float32(rd * lambda) // no cross-statement FMA
			cost += tc + float32(curbits)
			totBits += curbits
			if cost >= uplim {
				return uplim
			}
		}
	} else {
		// i+4 <= size enumerates the identical i as i < size: every
		// scalefactor-band width in SwbSize1024/SwbSize128 is a multiple of 4
		// (all 764 values verified), so size % 4 == 0. The C loop relies on the
		// same invariant. inSeg/qSeg are exact dim-length views of in and qcoefs
		// for this coefficient chunk: they cost one slice bounds check each and
		// let every inSeg[j]/qSeg[j] load run unchecked (a strided i+j index is
		// not provable to the bounds checker, but a length-4 slice is).
		for i := 0; i+4 <= size; i += 4 {
			inSeg := in[i : i+4]
			qSeg := qcoefs[i : i+4]
			curidx := 0
			for j := range 4 {
				curidx *= rng
				curidx += int(qSeg[j]) + off
			}
			curbits := int(sb[curidx])
			vec := cv[curidx*4 : curidx*4+4]
			var rd float32
			if d.unsigned {
				for j := range 4 {
					t := fmath.Absf(inSeg[j])
					quantized := float32(vec[j] * iq) // no FMA into di below
					di := t - quantized
					if vec[j] != 0.0 {
						curbits++
					}
					t2 := float32(quantized * quantized) // no cross-statement FMA
					qenergy += t2
					t3 := float32(di * di)
					rd += t3
				}
			} else {
				for j := range 4 {
					quantized := float32(vec[j] * iq)    // no FMA into di below
					t2 := float32(quantized * quantized) // no cross-statement FMA
					qenergy += t2
					di := inSeg[j] - quantized
					t3 := float32(di * di)
					rd += t3
				}
			}
			tc := float32(rd * lambda) // no cross-statement FMA
			cost += tc + float32(curbits)
			totBits += curbits
			if cost >= uplim {
				return uplim
			}
		}
	}

	if resBits != nil {
		*resBits = totBits
	}
	if energy != nil {
		*energy = qenergy
	}
	return cost
}

// QuantizeAndEncodeBand quantizes one band and writes its codewords, sign bits
// and escapes. rtz selects round-to-zero quantization for codebook 11 in
// near-clipping windows. Mirrors aaccoder.c:quantize_and_encode_band and the
// put_bits half of quantize_and_encode_band_cost_template (aaccoder.c:168-185
// and 279-285 @ d09d5afc3a); the cost half is quantizeAndEncodeBandCost. The C
// computes the cost here too and discards it, and stops writing once it
// overflows to +Inf, which truncates very loud bands; this writes every band in
// full. The lambda parameter is kept for parity with the C.
//
// The band is a multiple of four wide, as every swb width is, and at most 96.
func (c *Coder) QuantizeAndEncodeBand(pb *bits.Writer, in []float32,
	scaleIdx, cb int, _ float32, rtz bool) {
	d := cbDescriptors[cb]
	if d.zeroLike {
		return
	}
	rounding := float32(RoundStandard)
	if rtz && cb == EscBT {
		rounding = RoundToZero
	}
	qIdx := tables.PowSF2Zero - scaleIdx + ScaleOnePos - ScaleDiv512
	q := tables.Pow2SF[qIdx]
	maxval := int(tables.CBMaxval[cb])
	scaled := c.scoefs[:len(in)]
	dsp.AbsPow34(scaled, in)
	qcoefs := c.qcoefs[:len(in)]
	dsp.QuantizeBands(qcoefs, in, scaled, !d.unsigned, maxval, tables.Pow34SF[qIdx], rounding)
	sb, codes := tables.SpectralBits[cb-1], tables.SpectralCodes[cb-1]
	rng := int(tables.CBRange[cb])
	off := 0
	if !d.unsigned {
		off = maxval
	}
	dim := 4
	if d.pair {
		dim = 2
	}
	for i := 0; i+dim <= len(qcoefs); i += dim {
		inSeg, qSeg := in[i:i+dim], qcoefs[i:i+dim]
		curidx := 0
		var signs uint32
		nsigns := 0
		for j, qv := range qSeg {
			curidx = curidx*rng + int(qv) + off
			if d.unsigned && qv != 0 {
				signs <<= 1
				if inSeg[j] < 0 {
					signs |= 1
				}
				nsigns++
			}
		}
		// One Put for the codeword and its sign bits: at most 16 + 4 bits.
		pb.Put(int(sb[curidx])+nsigns, uint32(codes[curidx])<<nsigns|signs)
		if d.escape {
			for j, qv := range qSeg {
				if qv == 16 {
					coef := clip(quant(fmath.Absf(inSeg[j]), q, rounding), 16, (1<<13)-1)
					length := log2i(coef)
					pb.Put(length-4+1, uint32(1)<<(length-4+1)-2)
					pb.Put(length, uint32(coef))
				}
			}
		}
	}
}

// quantizeBandCost mirrors aacenc_quantization.h:quantize_band_cost
// @ d09d5afc3a.
func (c *Coder) quantizeBandCost(in, scaled []float32, scaleIdx, cb int,
	lambda, uplim float32, resBits *int, energy *float32) float32 {
	return c.quantizeAndEncodeBandCost(in, scaled, scaleIdx, cb,
		lambda, uplim, resBits, energy, RoundStandard)
}

// quantizeBandCostCached memoizes quantizeBandCost per (scalefactor, band)
// slot. Mirrors aacenc_quantization_misc.h:quantize_band_cost_cached
// @ d09d5afc3a.
func (c *Coder) quantizeBandCostCached(w, g int, in, scaled []float32,
	scaleIdx, cb int, lambda, uplim float32, resBits *int, energy *float32,
	rtz int8) float32 {
	m := c.Cache
	entry := &m.entries[scaleIdx][w*16+g]
	if entry.generation != m.generation || entry.cb != int8(cb) || entry.rtz != rtz {
		b := 0
		entry.rd = c.quantizeBandCost(in, scaled, scaleIdx, cb, lambda, uplim,
			&b, &entry.energy)
		entry.bits = int32(b)
		entry.cb = int8(cb)
		entry.rtz = rtz
		entry.generation = m.generation
	}
	if resBits != nil {
		*resBits = int(entry.bits)
	}
	if energy != nil {
		*energy = entry.energy
	}
	return entry.rd
}

// FindMaxVal returns the maximum pow34-scaled magnitude of a band across a
// window group. Mirrors aacenc_utils.h:find_max_val @ d09d5afc3a.
func FindMaxVal(groupLen, swbSize int, scaled []float32) float32 {
	var maxval float32
	for w2 := range groupLen {
		for i := range swbSize {
			maxval = max(maxval, scaled[w2*128+i])
		}
	}
	return maxval
}

// FindMinBook returns the smallest codebook able to represent a band whose
// pow34 maximum is maxval at scalefactor index sf. Mirrors
// aacenc_utils.h:find_min_book @ d09d5afc3a, with the quantized maximum compared
// before the conversion: a very loud band is past the range of int. A NaN gives the
// escape codebook too, but the band cost and QuantizeAndEncodeBand take finite
// coefficients only.
func FindMinBook(maxval float32, sf int) int {
	q34 := tables.Pow34SF[tables.PowSF2Zero-sf+ScaleOnePos-ScaleDiv512]
	t := float32(maxval * q34) // no FMA: round the product before the add
	qmaxval := t + cQuant
	if !(qmaxval < float32(len(tables.MaxvalCB))) {
		return 11
	}
	return int(tables.MaxvalCB[int(qmaxval)])
}
