// SPDX-License-Identifier: LGPL-2.1-or-later

package coder

import (
	"math"
	"math/rand"
	"testing"

	"github.com/tphakala/go-aac/internal/dsp"
	"github.com/tphakala/go-aac/internal/fmath"
	"github.com/tphakala/go-aac/internal/tables"
)

// nmrBandCurveRef is nmr_band_curve @ d09d5afc3a with the loops as in the C: one whole-band
// cost per candidate, through quantizeBandCost.
func nmrBandCurveRef(c *Coder, sce *SingleChannelElement, w, start, size, lo, step, maxn int,
	invthr, maxval float32) (nd []float32, nb []int32) {
	for o := 0; o < maxn && lo+o*step <= ScaleMaxPos; o++ {
		cb := FindMinBook(maxval, lo+o*step)
		if cb <= 0 {
			break
		}
		var dist float32
		btot := 0
		for w2 := range sce.ICS.GroupLen[w] {
			b, s := 0, start+w2*128
			dist += c.quantizeBandCost(sce.Coeffs[s:s+size], c.scoefs[s:s+size], lo+o*step, cb, 1, fmath.Inf32(), &b, nil)
			btot += b
		}
		nd = append(nd, (dist-float32(btot))*invthr)
		nb = append(nb, int32(btot))
	}
	return nd, nb
}

// curveBand is a band under test: one coefficient slice per window of its group.
type curveBand [][]float32

// checkCurveEquiv requires nmrBandCurve to match nmrBandCurveRef bit for bit, and the scalar loops
// to match what it left for the last window, so a run with the kernels covers both. The scratch and the
// coefficients around the band hold values that spoil any sum they are read into.
func checkCurveEquiv(t *testing.T, c *Coder, band curveBand, lo, step, maxn int, invthr float32) {
	t.Helper()
	const start = 16
	size := len(band[0])
	sce := &SingleChannelElement{}
	sce.ICS.SwbSizes = []uint8{uint8(size)}
	sce.ICS.GroupLen[0] = len(band)
	for i := range sce.Coeffs {
		sce.Coeffs[i] = -1e18
	}
	for w, in := range band {
		copy(sce.Coeffs[start+w*128:], in)
	}
	dsp.AbsPow34(c.scoefs[:], sce.Coeffs[:])
	maxval := FindMaxVal(len(band), size, c.scoefs[start:])
	s := &c.curve
	for o := range s.slot {
		s.slot[o], s.cost[o], s.bits[o] = 0, 1e30, 1<<20
	}
	for o := range s.dist {
		s.dist[o], s.sum[o] = 1e30, 1<<20
	}
	var nd [NMRNCand]float32
	var nb [NMRNCand]int32
	nd[0], nb[0] = 1234, 5678
	wantNd, wantNb := nmrBandCurveRef(c, sce, 0, start, size, lo, step, maxn, invthr, maxval)
	n := c.nmrBandCurve(sce, 0, 0, start, lo, step, maxn, invthr, maxval, &nd, &nb)
	if n != len(wantNd) {
		t.Fatalf("lo %d step %d maxn %d size %d: %d candidates, want %d", lo, step, maxn, size, n, len(wantNd))
	}
	if n == 0 && (nd[0] != 1234 || nb[0] != 5678) {
		t.Fatalf("lo %d step %d: a curve without candidates wrote nd[0] = %v, nb[0] = %d", lo, step, nd[0], nb[0])
	}
	for o := range wantNd {
		if math.Float32bits(nd[o]) != math.Float32bits(wantNd[o]) || nb[o] != wantNb[o] {
			t.Fatalf("lo %d step %d candidate %d/%d (book %d, %d windows of %v): got (%v, %d), want (%v, %d)", lo, step, o, n,
				FindMinBook(maxval, lo+o*step), len(band), band[0], nd[o], nb[o], wantNd[o], wantNb[o])
		}
	}
	last := start + (len(band)-1)*128
	in, scaled := sce.Coeffs[last:last+size], c.scoefs[last:last+size]
	for o := range n {
		sf := lo + o*step
		q34, iq, qs := curveSF1.q34[sf], curveSF1.iq[sf], curveSF1.qs[sf]
		var cost float32
		var bits int32
		if FindMinBook(maxval, sf) > 4 {
			cost, bits = curvePairsScalar(in, scaled, q34, iq, qs, int(s.slot[o]))
		} else {
			cost, bits = curveQuadsScalar(in, scaled, q34, iq, int(s.slot[o]))
		}
		if math.Float32bits(cost) != math.Float32bits(s.cost[o]) || bits != s.bits[o] {
			t.Fatalf("sf %d, slot %d, last window %v: scalar (%v, %d), dispatched (%v, %d)", sf, s.slot[o], in, cost, bits, s.cost[o], s.bits[o])
		}
	}
}

// curveIQ is the dequantizer step at scalefactor sf, as quantizeAndEncodeBandCost computes it.
func curveIQ(sf int) float32 { return tables.Pow2SF[tables.PowSF2Zero+sf-ScaleOnePos+ScaleDiv512] }

// escapeBoundaries returns the clipped escape (165140 * iq) at scalefactor sf and the magnitudes
// below it whose escape index lands on 8190 and 8191 (the table entries the loop dequantizes) and
// on 8192 (165135 in the scaled domain is inside [8191.5946^(4/3), 165140), so it stays below the
// clipped escape yet quantizes past the 8191 clamp with standard rounding). Indices above 8192 are
// unreachable below the clipped escape. It fails if a magnitude does not land there.
func escapeBoundaries(t *testing.T, sf int) (clipped float32, escapes []float32) {
	t.Helper()
	iq := curveIQ(sf)
	clipped = float32(165140.0 * iq)
	escapes = []float32{tables.Pow43[8190] * iq, tables.Pow43[8191] * iq, 165135 * iq, 165129.6 * iq}
	qs := tables.Pow2SF[tables.PowSF2Zero-sf+ScaleOnePos-ScaleDiv512]
	for i, want := range []int{8190, 8191, 8192, 8192} {
		if got := quant(escapes[i], qs, RoundStandard); got != want || escapes[i] >= clipped {
			t.Fatalf("sf %d: escapes[%d] quantizes to %d (clipped %v), want %d below the clipped escape", sf, i, got, escapes[i] >= clipped, want)
		}
	}
	return clipped, escapes
}

// fillBandCostInput fills in with a seeded spectrum that covers every branch
// of the band-cost loop: exact zeros and negative zeros (no sign bit), small
// values (low codebook indices), and values up to 1e4 times the band scale,
// which push codebook 11 into escapes and past clippedEscape at the low
// scalefactors.
func fillBandCostInput(in []float32, rng *rand.Rand) {
	scale := float32(math.Pow(10, float64(rng.Intn(9))-2))
	for i := range in {
		v := float32(rng.NormFloat64()) * scale
		switch rng.Intn(12) {
		case 0:
			v = 0
		case 1:
			v = float32(math.Copysign(0, -1))
		case 2:
			v *= 1e4
		}
		in[i] = v
	}
}

// TestNMRBandCurveBoundaries puts coefficients at the limits of the quantizer into every lane:
// the smallest magnitude that rounds to each codebook's first value, as the band maximum, and
// the one below it; then the clipped escape, its neighbours and both sides of the 8191 clamp.
func TestNMRBandCurveBoundaries(t *testing.T) {
	var c Coder
	for _, step := range []int{nmrStep, nmrCoarse} {
		for _, lo := range []int{60, 101, 110} {
			for lane := range 17 {
				sf := lo + lane*step
				for _, k := range []int{1, 2, 3, 5, 8, 13, 16} {
					v := curveFirst(t, k, sf)
					below := math.Nextafter32(v, 0)
					checkCurveEquiv(t, &c, curveBand{{v, -v, 0, below, v, -below, 0, v}}, lo, step, 18, 1)
					checkCurveEquiv(t, &c, curveBand{{0, below, -below, 0, below, 0, 0, -below}}, lo, step, 18, 1)
				}
				clipped, escapes := escapeBoundaries(t, sf)
				var band []float32
				for _, v := range append(escapes, clipped, math.Nextafter32(clipped, 0),
					math.Nextafter32(clipped, fmath.Inf32()), 4*clipped) {
					band = append(band, v, -v)
				}
				checkCurveEquiv(t, &c, curveBand{band}, lo, step, 18, 1)
			}
		}
	}
}

// curveFirst returns the smallest magnitude that quantizes to k at scalefactor sf.
func curveFirst(t *testing.T, k, sf int) float32 {
	t.Helper()
	q34 := tables.Pow34SF[tables.PowSF2Zero-sf+ScaleOnePos-ScaleDiv512]
	v := float32(math.Pow(float64(k)-RoundStandard, 4.0/3)) * curveIQ(sf)
	v -= v * 1e-5
	for range 1000 {
		var p [1]float32
		dsp.AbsPow34(p[:], []float32{v})
		if q := int(float32(p[0]*q34) + cQuant); q == k {
			return v
		}
		v = math.Nextafter32(v, fmath.Inf32())
	}
	t.Fatalf("sf %d: no magnitude near %v quantizes to %d", sf, v, k)
	return 0
}

// TestNMRBandCurveShapes sweeps band widths, window groups and candidate counts, up to and past
// scalefactor 255. Single windows spread over many magnitudes; groups are uniform noise, which
// reaches all 765 codeword indices of the six books. A loud band, up to 40 quantizer steps at
// scalefactor 255, keeps its candidates to the end of the parameter tables. A last pair of curves
// has a window loud enough for a cost of +Inf, where the C stops early and reports no bits.
func TestNMRBandCurveShapes(t *testing.T) {
	r := rand.New(rand.NewSource(139))
	var c Coder
	for size := 4; size <= 96; size += 4 {
		for windows := 1; windows <= 4; windows++ {
			band := make(curveBand, windows)
			for w := range band {
				band[w] = make([]float32, size)
				fillBandCostInput(band[w], r)
				if windows > 1 {
					for i := range band[w] {
						band[w][i] = 1000 * float32(1+size%5) * (2*r.Float32() - 1)
					}
				}
			}
			for _, maxn := range []int{1, 2, 7, 8, 9, 11, 16, 17, NMRNCand - 1, NMRNCand} {
				lo := r.Intn(200)
				checkCurveEquiv(t, &c, band, lo, nmrStep, maxn, 0.37)
				checkCurveEquiv(t, &c, band, lo, nmrCoarse, maxn, 0.37)
				checkCurveEquiv(t, &c, band, ScaleMaxPos-maxn/2, nmrStep, maxn, 0.37)
			}
			loud := make(curveBand, windows)
			for w := range loud {
				loud[w] = make([]float32, size)
				for i := range loud[w] {
					loud[w][i] = 1e13 * (2*r.Float32() - 1)
				}
			}
			checkCurveEquiv(t, &c, loud, 200, nmrStep, NMRNCand, 0.37)
			for phase := range nmrCoarse {
				checkCurveEquiv(t, &c, loud, 200+phase, nmrCoarse, NMRNCand, 0.37)
			}
			band[0][0] = 3e19
			checkCurveEquiv(t, &c, band, 200, nmrStep, 17, 0.37)
			checkCurveEquiv(t, &c, band, 100, nmrCoarse, NMRNCand, 0.37)
		}
	}
	checkCurveEquiv(t, &c, curveBand{make([]float32, 8)}, 100, nmrStep, 17, 1) // no candidate
}

// TestNMRBandCurvePastIntRange requires every candidate, a cost of +Inf and no bits from a band
// whose quantized values are past the range of int. The expected values are written out, so they do
// not depend on how the reference limits the same conversions.
func TestNMRBandCurvePastIntRange(t *testing.T) {
	const maxn = 12
	for _, v := range []float32{1e25, 1e30} { // the second overflows AbsPow34 to +Inf as well
		for _, step := range []int{nmrStep, nmrCoarse} {
			var c Coder
			sce := &SingleChannelElement{}
			sce.ICS.SwbSizes = []uint8{8}
			sce.ICS.GroupLen[0] = 1
			for i := range 8 {
				sce.Coeffs[i] = v * float32(1-2*(i&1))
			}
			dsp.AbsPow34(c.scoefs[:], sce.Coeffs[:])
			var nd [NMRNCand]float32
			var nb [NMRNCand]int32
			n := c.nmrBandCurve(sce, 0, 0, 0, 0, step, maxn, 1, c.scoefs[0], &nd, &nb)
			if n != maxn {
				t.Fatalf("%v, step %d: %d candidates, want %d", v, step, n, maxn)
			}
			for o := range n {
				sf := o * step
				cost, bits := curvePairsScalar(sce.Coeffs[:8], c.scoefs[:8], curveSF1.q34[sf], curveSF1.iq[sf], curveSF1.qs[sf], int(c.curve.slot[o]))
				if nd[o] != fmath.Inf32() || nb[o] != 0 || cost != fmath.Inf32() || bits != 0 {
					t.Errorf("%v, scalefactor %d: dispatched (%v, %d), scalar (%v, %d), want (+Inf, 0)", v, sf, nd[o], nb[o], cost, bits)
				}
			}
		}
	}
}

// FuzzNMRBandCurveEquiv draws whole curves over the shapes the encoder uses and past them.
func FuzzNMRBandCurveEquiv(f *testing.F) {
	f.Add(uint8(20), uint8(100), uint8(16), uint8(0), false, int64(1))
	f.Add(uint8(7), uint8(3), uint8(95), uint8(0), true, int64(2))
	f.Add(uint8(1), uint8(140), uint8(10), uint8(2), true, int64(3))
	f.Fuzz(func(t *testing.T, sizeR, lo, maxnR, windowsR uint8, coarse bool, seed int64) {
		r := rand.New(rand.NewSource(seed))
		band := make(curveBand, 1+windowsR%8)
		for w := range band {
			band[w] = make([]float32, 4*(1+int(sizeR)%24))
			fillBandCostInput(band[w], r)
		}
		step := nmrStep
		if coarse {
			step = nmrCoarse
		}
		var c Coder
		checkCurveEquiv(t, &c, band, int(lo), step, 1+int(maxnR)%NMRNCand, float32(math.Exp(r.Float64()*20-10)))
	})
}
