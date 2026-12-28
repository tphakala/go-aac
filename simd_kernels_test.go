// SPDX-License-Identifier: LGPL-2.1-or-later

package aac

import (
	"path/filepath"
	"testing"

	"github.com/tphakala/go-aac/internal/coder"
	"github.com/tphakala/go-aac/internal/dec"
	"github.com/tphakala/go-aac/internal/dsp"
	"github.com/tphakala/go-aac/internal/fdsp"
	"github.com/tphakala/go-aac/internal/mdct"
	"github.com/tphakala/go-aac/internal/psy"
	"github.com/tphakala/go-aac/internal/simdbuild"
	"github.com/tphakala/go-aac/internal/tx"
)

// TestSIMDEnabledMatchesKernels asserts that what SIMDEnabled reports is what
// the kernel packages actually compiled.
//
// internal/simdbuild derives its answer from the build tag on its own files,
// never from the dispatch files, so nothing else stops the two from drifting.
// Moving a kernel pair to a different tag, a per-kernel tag for instance, would
// still compile and would still pass every equivalence and oracle test, because
// a scalar kernel matches the scalar reference trivially. The accessor would
// then disagree with the kernel actually in the binary. This assertion is what
// catches that.
//
// It checks which dispatch file each package compiled, not that the compiled
// dispatch reaches github.com/tphakala/simd. Every dispatch pair gated on noasm
// owes this file a <Kernel>IsSIMD constant and a line in the table, and an
// internal/*/*_simd.go file without a line fails the test.
//
// This file carries no build tag on purpose, so the assertion runs in both
// builds rather than only in the one the tag selects. It does not subsume the
// tagged pair in simd_noasm_test.go and simd_simd_test.go: those are each gated
// by a literal build tag (noasm / !noasm) that this file never carries.
func TestSIMDEnabledMatchesKernels(t *testing.T) {
	isSIMD := map[string]bool{
		"internal/coder/bandcost_simd.go":      coder.BandCostIsSIMD,
		"internal/coder/nmr_curve_simd.go":     coder.NMRCurveIsSIMD,
		"internal/coder/nmr_trellis_simd.go":   coder.NMRTrellisIsSIMD,
		"internal/dec/packs16_simd.go":         dec.PackS16IsSIMD,
		"internal/dsp/abspow34_simd.go":        dsp.AbsPow34IsSIMD,
		"internal/dsp/maxabs_simd.go":          dsp.MaxAbsIsSIMD,
		"internal/dsp/quantizebands_simd.go":   dsp.QuantizeBandsIsSIMD,
		"internal/fdsp/fmulwindow_simd.go":     fdsp.VectorFmulWindowIsSIMD,
		"internal/mdct/fftstage_simd.go":       mdct.FFTStageIsSIMD,
		"internal/psy/hpfilter_simd.go":        psy.HpFilterIsSIMD,
		"internal/simdbuild/simdbuild_simd.go": simdbuild.Enabled,
		"internal/tx/imdct_simd.go":            tx.IMDCTIsSIMD,
	}
	for file, got := range isSIMD {
		if got != SIMDEnabled() {
			t.Errorf("%s: compiled as SIMD = %v, SIMDEnabled() = %v", file, got, SIMDEnabled())
		}
	}
	// No matches when the test binary runs away from the source tree.
	files, err := filepath.Glob("internal/*/*_simd.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if _, ok := isSIMD[filepath.ToSlash(file)]; !ok {
			t.Errorf("%s is a dispatch file with no entry in this test", file)
		}
	}
}
