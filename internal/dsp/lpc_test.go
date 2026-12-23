// SPDX-License-Identifier: LGPL-2.1-or-later
package dsp

import (
	"math"
	"sync"
	"testing"

	"github.com/tphakala/go-aac/internal/fmath"
)

func TestLPCSinePredictability(t *testing.T) {
	// A strongly periodic input must be highly predictable: large prediction
	// gain and a first reflection coefficient close to -cos(w).
	// Issue #10 expected RefToLPC to recover the exact sine recursion
	// coefficients [-2cos(w), +1]. That expectation is wrong for
	// ff_lpc_calc_ref_coefs_f: its unnormalized truncated autocorrelation
	// (r_j ~ (N-j)/2 cos(w j)) regularizes the second reflection coefficient
	// heavily. The real C @ d09d5afc3a returns ref = [-0.99409, 0.84422] for
	// this input, matching this port, so the theory values were never
	// reachable. Exact behavior is pinned by TestLPCGolden against C
	// fixtures; this test keeps the physics checks that do hold.
	const n, w, amp = 1024, 0.1, 1000
	samples := make([]float32, n)
	for i := range samples {
		samples[i] = amp * float32(math.Sin(w*float64(i)))
	}
	ref := make([]float64, 2)
	scratch := make([]float64, n)
	gain := CalcRefCoefs(samples, 2, ref, false, scratch)
	if !(gain > 100) {
		t.Fatalf("prediction gain = %v, want > 100 for a pure sine", gain)
	}
	if d := math.Abs(ref[0] + math.Cos(w)); d > 2e-3 {
		t.Errorf("ref[0] = %v, want about %v (diff %g)", ref[0], -math.Cos(w), d)
	}
}

func TestRefToLPC(t *testing.T) {
	// Hand-computed from the compute_lpc_coefs recursion (exact in float32):
	// i=0: r = +0.5  -> lpc[0] = 0.5
	// i=1: r = -0.25 -> lpc[1] = -0.25; lpc[0] = 0.5 + (-0.25)*0.5 = 0.375
	ref := []float32{-0.5, 0.25}
	lpc := make([]float32, 2)
	RefToLPC(ref, 2, lpc)
	if lpc[0] != 0.375 || lpc[1] != -0.25 {
		t.Errorf("lpc = %v, want [0.375 -0.25]", lpc)
	}
}

func TestAutocorrMirrorsC(t *testing.T) {
	// FFmpeg's lpc_compute_autocorr_c seeds every lag sum with 1.0, so the
	// expected values carry a +1 bias vs the textbook autocorrelation.
	// Issue #10 expected 14 and 8 (no bias), which does not match the C
	// @ d09d5afc3a.
	x := []float64{1, 2, 3}
	out := make([]float64, 2)
	Autocorr(x, 1, out)
	if out[0] != 15 {
		t.Errorf("autoc[0] = %v, want 15 (1 + 1*1+2*2+3*3)", out[0])
	}
	if out[1] != 9 {
		t.Errorf("autoc[1] = %v, want 9 (1 + 1*2 + 2*3)", out[1])
	}
}

// refCalcRefCoefs is ff_lpc_calc_ref_coefs_f as the C writes it: one cosine per
// sample pair and one pass per lag, with no cached window and no shared passes.
func refCalcRefCoefs(samples []float32, order int, ref []float64, applyWindow bool) float64 {
	n := len(samples)
	x := make([]float64, n)
	for i := 0; i <= n/2; i++ {
		w := 1.0
		if applyWindow {
			w = 0.5 - float64(0.5*fmath.Cos(2*math.Pi*float64(i)/float64(n-1)))
		}
		x[i] = w * float64(samples[i])
		x[n-1-i] = w * float64(samples[n-1-i])
	}
	autoc := make([]float64, order+1)
	for j := range autoc {
		autoc[j] = 1
		for i := j; i < n; i++ {
			autoc[j] += float64(x[i] * x[i-j])
		}
	}
	errs := make([]float64, order)
	ComputeRefCoefs(autoc, order, ref, errs)
	avg := 0.0
	for _, e := range errs {
		avg = (avg + e) / 2
	}
	return autoc[0] / avg
}

// TestCalcRefCoefsMatchesDirect requires the bits of refCalcRefCoefs from
// CalcRefCoefs over a sequence of region lengths that alternates, repeats and
// returns to earlier ones, so a window cached for one length and served to
// another fails. TestLPCGolden allows 1e-9, which hides a changed summation
// order. Orders 6 and 7 are the encoder's; the short lengths leave fewer samples
// than lags in a pass.
func TestCalcRefCoefsMatchesDirect(t *testing.T) {
	noise := lcgNoise1024()
	for i := range noise {
		noise[i] *= float32(math.Ldexp(1, i*7%23-11)) // spread the exponents so that every sum rounds
	}
	for step, n := range []int{1024, 368, 32, 368, 96, 5, 380, 33, 32, 8, 380, 3, 5} {
		for _, order := range []int{1, 6, 7, 12} {
			for _, applyWindow := range []bool{true, false} {
				samples := noise[step : step+min(n, len(noise)-step)]
				got, want := make([]float64, order), make([]float64, order)
				gain := CalcRefCoefs(samples, order, got, applyWindow, make([]float64, 1024))
				wantGain := refCalcRefCoefs(samples, order, want, applyWindow)
				if math.Float64bits(gain) != math.Float64bits(wantGain) {
					t.Errorf("step %d n %d order %d window %v: gain %v, want %v", step, n, order, applyWindow, gain, wantGain)
				}
				for i := range want {
					if math.Float64bits(got[i]) != math.Float64bits(want[i]) {
						t.Errorf("step %d n %d order %d window %v: ref[%d] = %v, want %v", step, n, order, applyWindow, i, got[i], want[i])
					}
				}
			}
		}
	}
}

// TestCalcRefCoefsConcurrent fills the window cache from several goroutines at
// once, on lengths no other test in the package uses, so that -race reports a
// cache that is not synchronized.
func TestCalcRefCoefsConcurrent(t *testing.T) {
	const order = 6
	noise := lcgNoise1024()
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			got, want, scratch := make([]float64, order), make([]float64, order), make([]float64, 1024)
			<-start
			for n := 400; n < 464; n++ {
				gain := CalcRefCoefs(noise[:n], order, got, true, scratch)
				if wantGain := refCalcRefCoefs(noise[:n], order, want, true); math.Float64bits(gain) != math.Float64bits(wantGain) {
					t.Errorf("n %d: gain %v, want %v", n, gain, wantGain)
				}
			}
		})
	}
	close(start)
	wg.Wait()
}
