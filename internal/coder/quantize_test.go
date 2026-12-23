// SPDX-License-Identifier: LGPL-2.1-or-later

package coder

import (
	"testing"

	gbits "github.com/tphakala/go-aac/internal/bits"
	"github.com/tphakala/go-aac/internal/dsp"
	"github.com/tphakala/go-aac/internal/fmath"
)

// TestQuantizeAndEncodeBandWritesWholeBand pins that a band is written in full
// where its rate-distortion cost overflows float32 part way through. 9e15 is the
// largest coefficient the encoder accepts, at two scalefactors; at the lower one
// the quantized values pass 1<<31. The last two cases pass 1<<63 and MaxFloat32.
// Every escape still has to be the largest one.
func TestQuantizeAndEncodeBandWritesWholeBand(t *testing.T) {
	in := make([]float32, 96)
	var c Coder
	for _, tc := range []struct {
		coef     float32
		scaleIdx int
	}{{9e15, 160}, {9e15, ScaleOnePos}, {3e17, 0}, {fmath.MaxFloat32, ScaleOnePos}} {
		for i := range in {
			in[i] = tc.coef
		}
		scaleIdx := tc.scaleIdx
		want := 0
		c.quantizeBandCost(in, nil, scaleIdx, EscBT, 0, fmath.Inf32(), &want, nil)
		pb := gbits.NewWriter(nil)
		c.QuantizeAndEncodeBand(pb, in, scaleIdx, EscBT, 65536, false)
		if pb.Count() != want {
			t.Errorf("%v at scalefactor %d: wrote %d bits of a %d-bit band", tc.coef, scaleIdx, pb.Count(), want)
		}
	}
}

// TestFindMinBookLoud requires codebook 11 for every band above the other
// codebooks' range, also where the quantized maximum passes 1<<31 (9e15 is the
// largest coefficient the encoder accepts), 1<<63 or MaxFloat32.
func TestFindMinBookLoud(t *testing.T) {
	for _, tc := range []struct {
		coef float32
		sf   int
	}{{9e15, 140}, {9e15, 0}, {3e17, 0}, {fmath.MaxFloat32, 0}, {fmath.MaxFloat32, ScaleMaxPos}} {
		var maxval [1]float32
		dsp.AbsPow34(maxval[:], []float32{tc.coef})
		if cb := FindMinBook(maxval[0], tc.sf); cb != EscBT {
			t.Errorf("%v at scalefactor %d: codebook %d, want %d", tc.coef, tc.sf, cb, EscBT)
		}
	}
	if cb := FindMinBook(fmath.NaN32(), ScaleOnePos); cb != EscBT {
		t.Errorf("NaN: codebook %d, want %d", cb, EscBT)
	}
}

// TestBandCostCacheOutlivesCoder hands the memo of one Coder to a second, zero one, as
// enc.Encoder.Reset does. The stamp has to come with it: a stamp that started over would serve the
// first one's entries.
func TestBandCostCacheOutlivesCoder(t *testing.T) {
	var costs [2]float32
	m := new(BandCostCache)
	for i, in := range [2][]float32{{400, -300, 200, 100}, {4, -3, 2, 1}} {
		c := Coder{Cache: m}
		c.CacheInit()
		costs[i] = c.quantizeBandCostCached(0, 0, in, nil, 120, EscBT, 1, fmath.Inf32(), nil, nil, 0)
	}
	if costs[0] == costs[1] {
		t.Errorf("the second Coder got cost %v of the first one's search", costs[1])
	}
}

// TestBandCostCacheWrap requires entries to be recomputed after the 16-bit generation counter has
// gone all the way round, when it comes back to the stamp they carry. A cleared entry has stamp 0
// and codebook 0, so it must not match a search with codebook 0 either.
func TestBandCostCacheWrap(t *testing.T) {
	c := Coder{Cache: new(BandCostCache)}
	cost := func(w int, in []float32) float32 {
		return c.quantizeBandCostCached(w, 0, in, nil, 120, EscBT, 1, fmath.Inf32(), nil, nil, 0)
	}
	c.CacheInit()
	loud, quiet := []float32{400, -300, 200, 100}, []float32{4, -3, 2, 1}
	stale := cost(0, loud)
	cost(1, loud)
	for range 1<<16 - 1 {
		c.CacheInit()
	}
	if got := c.quantizeBandCostCached(2, 0, quiet, nil, 120, 0, 1, fmath.Inf32(), nil, nil, 0); got != 30 {
		t.Errorf("codebook 0 after the wrap: cost %v, want the band energy 30", got)
	}
	for w := range 2 { // 65535 searches later, and one more in case 0 is a stamp too
		if got := cost(w, quiet); got == stale {
			t.Errorf("window %d: cost %v is from 1<<16 searches ago", w, got)
		}
		c.CacheInit()
	}
}
