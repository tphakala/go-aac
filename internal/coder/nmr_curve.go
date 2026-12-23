// SPDX-License-Identifier: LGPL-2.1-or-later

package coder

import (
	"github.com/tphakala/go-aac/internal/fmath"
	"github.com/tphakala/go-aac/internal/tables"
)

// The kernels cost whole vectors of candidates, at most curvePad-1 past the last one asked for.
const (
	curvePad   = 8
	curveLanes = NMRNCand + curvePad
	curveEsc   = 16 // quantized magnitude that carries an escape
	curveMax   = 96 // widest band; the amd64 pair kernel has a stack record per pair
)

// curveScratch is nmrBandCurve's per-encoder scratch, one lane per candidate. The slot
// numbers a lane's codebook: 0 to 3 for books 5, 7, 9 and 11, and 0 to 1 for books 1 and 3.
type curveScratch struct {
	slot [curveLanes]int32
	cost [curveLanes]float32 // of one window
	bits [curveLanes]int32
	dist [NMRNCand]float32 // summed over a window group
	sum  [NMRNCand]int32
}

// curveParams holds the quantizer parameters of the candidates, in curveSF1 or curveSF8.
type curveParams struct{ q34, iq, qs []float32 }

// curveLUT is the constant block of the curve kernels. The assembly addresses it by offset.
type curveLUT struct {
	val      [curveEsc]float32 // 0: dequantized magnitude, the same in every codebook
	pairMul  [4][8]int32       // 64: index weights w0 | w1<<16, by sign bits of the pair, then slot
	pairBase [8]int32          // 192: index base by slot
	quadMul  [2][4][8]int32    // 224: the same for coefficients 0-1 and 2-3 of a quad
	quadBase [8]int32          // 480
	nib5     [4][8]uint32      // 512: book 5 lengths, by sign bits, then |q0|; 4 bits per |q1|
	nib7     [8]uint32         // 640: book 7 lengths, by q0; 4 bits per q1
}

var (
	curveTab      curveLUT
	curvePairBits [9*9 + 8*8 + 13*13 + 17*17]int32 // coded length with sign bits: books 5, 7, 9, 11
	curveQuadBits [81 + 81]int32                   // books 1, 3

	// Quantizer parameters by scalefactor, and the same decimated for the coarse step: every
	// eighth scalefactor from phase sf&7. The zeros past scalefactor 255 quantize to 0.
	curveSF1 struct {
		q34, iq, qs [ScaleMaxPos + 1 + curvePad]float32
	}
	curveSF8 [nmrCoarse]struct {
		q34, iq, qs [(ScaleMaxPos+1)/nmrCoarse + curvePad]float32
	}

	// curveSlot is the slot of tables.MaxvalCB's codebook for a quantized band maximum.
	curveSlot [len(tables.MaxvalCB)]int32
)

func init() {
	for sf := range ScaleMaxPos + 1 {
		q, t, i := tables.PowSF2Zero-sf+ScaleOnePos-ScaleDiv512, &curveSF8[sf%nmrCoarse], sf/nmrCoarse
		q34, iq, qs := tables.Pow34SF[q], tables.Pow2SF[tables.PowSF2Zero+sf-ScaleOnePos+ScaleDiv512], tables.Pow2SF[q]
		curveSF1.q34[sf], curveSF1.iq[sf], curveSF1.qs[sf] = q34, iq, qs
		t.q34[i], t.iq[i], t.qs[i] = q34, iq, qs
	}
	for i := range curveTab.val {
		curveTab.val[i] = tables.CodebookVectors[EscBT-1][i*2+1]
	}
	base := 0
	for slot, cb := range [4]int{5, 7, 9, 11} {
		r, off := int(tables.CBRange[cb]), curveIndexOffset(cb)
		for i := range r * r {
			curvePairBits[base+i] = int32(sectionGroupBits(cb, i/r-off, i%r-off))
		}
		curveTab.pairBase[slot] = int32(base + off*(r+1))
		curveWeights(&curveTab.pairMul, slot, cb, r, 1)
		curveSlotOf(slot, cb)
		base += r * r
	}
	for slot, cb := range [2]int{1, 3} {
		off := curveIndexOffset(cb)
		for i := range 81 {
			curveQuadBits[slot*81+i] = int32(sectionGroupBits(cb, i/27-off, i/9%3-off, i/3%3-off, i%3-off))
		}
		curveTab.quadBase[slot] = int32(slot*81 + off*(27+9+3+1))
		curveWeights(&curveTab.quadMul[0], slot, cb, 27, 9)
		curveWeights(&curveTab.quadMul[1], slot, cb, 3, 1)
		curveSlotOf(slot, cb)
	}
	for q0 := range 8 {
		for q1 := range 8 {
			curveTab.nib7[q0] |= uint32(sectionGroupBits(7, q0, q1)) << (4 * q1)
		}
	}
	for s := range 4 {
		sign0, sign1 := 1-2*(s&1), 1-2*(s>>1)
		for q0 := range 5 {
			for q1 := range 5 {
				curveTab.nib5[s][q0] |= uint32(sectionGroupBits(5, sign0*q0, sign1*q1)) << (4 * q1)
			}
		}
	}
}

// curveIndexOffset returns what a codebook adds to a quantized value before it indexes the
// lengths: its largest magnitude in a signed codebook, 0 otherwise.
func curveIndexOffset(cb int) int {
	if cbDescriptors[cb].unsigned {
		return 0
	}
	return int(tables.CBMaxval[cb])
}

// curveSlotOf fills curveSlot where tables.MaxvalCB picks codebook cb.
func curveSlotOf(slot, cb int) {
	for q, book := range tables.MaxvalCB {
		if int(book) == cb {
			curveSlot[q] = int32(slot)
		}
	}
}

// curveWeights fills one slot of a weight table: the index weights w0 and w1 of two
// coefficients, negated in a signed codebook where the coefficient is negative.
func curveWeights(t *[4][8]int32, slot, cb, w0, w1 int) {
	signed := !cbDescriptors[cb].unsigned
	for s := range t {
		a, b := w0, w1
		if signed && s&1 != 0 {
			a = -a
		}
		if signed && s&2 != 0 {
			b = -b
		}
		t[s][slot] = int32(uint32(uint16(a)) | uint32(b)<<16)
	}
}

// nmrBandCurve builds one coded band's (dist/threshold, bits) cost curve
// for candidates sf = lo + o*step, stopping when the band would drop
// (cb <= 0). Returns the candidate count; rows are left alone when it is 0.
// w is the first window of a group, lo is 0 to ScaleMaxPos, and step is
// nmrStep or nmrCoarse. Mirrors aaccoder_nmr.h:nmr_band_curve
// @ d09d5afc3a, with the loops exchanged: the C costs the band once per
// candidate through quantize_band_cost_cached, this walks the band once with a
// running cost per candidate. Every candidate still adds its terms in
// coefficient order, so the sums are the same.
func (c *Coder) nmrBandCurve(sce *SingleChannelElement, w, g, start, lo,
	step, maxn int, invthr, maxval float32, ndRow *[NMRNCand]float32,
	nbRow *[NMRNCand]int32) int {
	s := &c.curve
	p := curveParams{curveSF1.q34[lo:], curveSF1.iq[lo:], curveSF1.qs[lo:]}
	if step != nmrStep {
		t, i := &curveSF8[lo%nmrCoarse], lo/nmrCoarse
		p = curveParams{t.q34[i:], t.iq[i:], t.qs[i:]}
	}
	// FindMinBook per candidate. The quantized maximum falls as o rises, so the
	// candidates with a pair book, those above 2, come first.
	ncand, npair := 0, 0
	slot := s.slot[:min(maxn, (ScaleMaxPos-lo)/step+1)]
	for o, q34 := range p.q34[:len(slot)] {
		// Limited as a float: a loud band is past the range of a 32-bit int.
		q := int(min(float32(maxval*q34)+cQuant, float32(len(curveSlot)-1)))
		if q <= 0 {
			break
		}
		if q > 2 {
			npair = o + 1
		}
		slot[o] = curveSlot[q]
		ncand++
	}
	if ncand == 0 {
		return 0
	}
	// The slot of the lanes past the last candidate, see curvePairsAsm.
	*(*[curvePad]int32)(s.slot[ncand:]) = [curvePad]int32{1, 1, 1, 1, 1, 1, 1, 1}

	size := int(sce.ICS.SwbSizes[g])
	if size&3 != 0 || size > curveMax { // no swb table has such a band
		panic("go-aac: band width not supported by the curve kernels")
	}
	groupLen := sce.ICS.GroupLen[w]
	// Most bands are a single window. Summing those too costs 2 % of an encode (i5-7260U).
	cost, bits := s.cost[:ncand], s.bits[:ncand]
	if groupLen > 1 {
		cost, bits = s.dist[:ncand], s.sum[:ncand]
		clear(cost)
		clear(bits)
	}
	for w2 := range groupLen {
		in, scaled := sce.Coeffs[start+w2*128:][:size], c.scoefs[start+w2*128:][:size]
		if npair > 0 {
			s.pairs(in, scaled, &p, npair)
		}
		if npair < ncand {
			s.quads(in, scaled, &p, npair, ncand)
		}
		if groupLen > 1 {
			for o := range cost {
				cost[o] += s.cost[o]
				bits[o] += s.bits[o]
			}
		}
	}
	for o := range cost {
		ndRow[o] = (cost[o] - float32(bits[o])) * invthr
		nbRow[o] = bits[o]
	}
	return ncand
}

// pairs costs one window of a band for candidates 0 to n-1, all coded with a pair book.
func (s *curveScratch) pairs(in, scaled []float32, p *curveParams, n int) {
	if curveKernelOK {
		curvePairsAsm(&in[0], &scaled[0], &p.q34[0], &p.iq[0], &p.qs[0], &s.slot[0], &tables.Pow43, len(in), &s.cost[0], &s.bits[0], n)
		return
	}
	for o := range n {
		s.cost[o], s.bits[o] = curvePairsScalar(in, scaled, p.q34[o], p.iq[o], p.qs[o], int(s.slot[o]))
	}
}

// quads is pairs for candidates lo to n-1, all coded with a quad book.
func (s *curveScratch) quads(in, scaled []float32, p *curveParams, lo, n int) {
	if curveKernelOK {
		curveQuadsAsm(&in[0], &scaled[0], &p.q34[lo], &p.iq[lo], &s.slot[lo], len(in), &s.cost[lo], &s.bits[lo], n-lo)
		return
	}
	for o := lo; o < n; o++ {
		s.cost[o], s.bits[o] = curveQuadsScalar(in, scaled, p.q34[o], p.iq[o], int(s.slot[o]))
	}
}

// curvePairsScalar is one lane of curvePairsAsm: quantizeBandCost at lambda 1 without the
// energy, for a codebook the band maximum fits. A cost past MaxFloat32 reports no bits,
// because the C returns early there.
func curvePairsScalar(in, scaled []float32, q34, iq, qs float32, slot int) (cost float32, nbits int32) {
	scaled = scaled[:len(in)]
	clipped := 165140.0 * iq
	base, r := int(curveTab.pairBase[slot]), int(int16(curveTab.pairMul[0][slot]))
	bits := 0
	for i := 1; i < len(in); i += 2 {
		q0, q1 := curveEsc, curveEsc
		// Compared as floats: a loud coefficient is past the range of a 32-bit int.
		if t := float32(scaled[i-1]*q34) + cQuant; t < curveEsc {
			q0 = int(t)
		}
		if t := float32(scaled[i]*q34) + cQuant; t < curveEsc {
			q1 = int(t)
		}
		x0, x1 := in[i-1], in[i]
		s0, s1 := q0, q1
		if slot == 0 { // book 5 is signed
			if x0 < 0 {
				s0 = -s0
			}
			if x1 < 0 {
				s1 = -s1
			}
		}
		n := int(curvePairBits[base+s0*r+s1])
		t0, t1 := fmath.Absf(x0), fmath.Absf(x1)
		var v0, v1 float32
		var b int
		if q0 < curveEsc {
			v0 = float32(curveTab.val[q0] * iq)
		} else {
			v0, b = escapeCost(t0, iq, qs, clipped)
			n += b
		}
		if q1 < curveEsc {
			v1 = float32(curveTab.val[q1] * iq)
		} else {
			v1, b = escapeCost(t1, iq, qs, clipped)
			n += b
		}
		d0, d1 := t0-v0, t1-v1
		rd := float32(d0*d0) + float32(d1*d1)
		cost += rd + float32(n)
		bits += n
	}
	if cost > fmath.MaxFloat32 {
		bits = 0
	}
	return cost, int32(bits)
}

// curveQuadsScalar is one lane of curveQuadsAsm, as curvePairsScalar is of curvePairsAsm.
func curveQuadsScalar(in, scaled []float32, q34, iq float32, slot int) (cost float32, nbits int32) {
	scaled = scaled[:len(in)]
	base := int(curveTab.quadBase[slot])
	val := [4]float32{0, iq, float32(curveTab.val[2] * iq)}
	bits := 0
	for i := 3; i < len(in); i += 4 {
		x, sc := in[i-3:i+1:i+1], scaled[i-3:i+1:i+1]
		idx := base
		var rd float32
		for j, w := range [4]int{27, 9, 3, 1} {
			q := int(float32(sc[j]*q34) + cQuant)
			d := fmath.Absf(x[j]) - val[q&3]
			rd += float32(d * d)
			if slot == 0 && x[j] < 0 { // book 1 is signed
				q = -q
			}
			idx += q * w
		}
		n := int(curveQuadBits[idx])
		cost += rd + float32(n)
		bits += n
	}
	return cost, int32(bits)
}
