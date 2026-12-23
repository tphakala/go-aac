// SPDX-License-Identifier: LGPL-2.1-or-later

package coder

import (
	"testing"

	"github.com/tphakala/go-aac/internal/fmath"
	"github.com/tphakala/go-aac/internal/tables"
)

// TestSpecialBandScalefactorsSaturate pins that an energy which overflowed to
// +Inf gives the highest scalefactor of its band type on every architecture:
// 100 for intensity, reached in steps of at most 60 from 0, and 155 for noise.
func TestSpecialBandScalefactorsSaturate(t *testing.T) {
	sce := &SingleChannelElement{}
	sce.ICS.NumWindows = 1
	sce.ICS.GroupLen[0] = 1
	sce.ICS.NumSwb = int(tables.NumSwb1024[3])
	for g := range sce.ICS.NumSwb {
		sce.Zeroes[g] = g >= 4
	}
	want := [4]int{60, 100, 100, 155}
	for g := range want {
		sce.BandType[g] = IntensityBT
		sce.IsEner[g] = fmath.Inf32()
	}
	sce.BandType[3] = NoiseBT
	sce.PnsEner[3] = fmath.Inf32()
	SetSpecialBandScalefactors(sce)
	if got := [4]int(sce.SfIdx[:4]); got != want {
		t.Errorf("scalefactors %v, want %v", got, want)
	}

	// A NaN has no right scalefactor, but int(NaN) depends on the architecture and
	// the scalefactors must not. The position moves by at most 60 per band.
	for g := range want {
		sce.IsEner[g], sce.PnsEner[g] = fmath.NaN32(), fmath.NaN32()
	}
	want = [4]int{-60, -120, -155, -100}
	SetSpecialBandScalefactors(sce)
	if got := [4]int(sce.SfIdx[:4]); got != want {
		t.Errorf("scalefactors %v for NaN energies, want %v", got, want)
	}
	if pos := IntensityPosition(fmath.NaN32()); pos != -155 {
		t.Errorf("IntensityPosition(NaN) = %d, want -155", pos)
	}
}

// TestCoef2MinSFSaturates pins that a coefficient of +Inf gives the highest
// scalefactor on every architecture.
func TestCoef2MinSFSaturates(t *testing.T) {
	if got := Coef2MinSF(fmath.Inf32()); got != 255 {
		t.Errorf("Coef2MinSF(+Inf) = %d, want 255", got)
	}
}
