// SPDX-License-Identifier: LGPL-2.1-or-later
package dsp

import (
	"math"
	"sync/atomic"

	"github.com/tphakala/go-aac/internal/fmath"
)

// MaxLPCOrder mirrors MAX_LPC_ORDER (libavcodec/lpc.h @ d09d5afc3a).
const MaxLPCOrder = 32

// Autocorr computes autocorrelation lags 0..maxLag of x into out.
// Mirrors libavcodec/lpc.c:lpc_compute_autocorr_c @ d09d5afc3a, including
// its bias: every lag sum is seeded with 1.0, not 0 (the C reads one zero
// sample of left padding for odd lags, which contributes nothing, so the
// per-lag accumulation order below is identical to the C's paired loop).
// Four lags share each pass where there are four left: every lag keeps its own
// sum in ascending order, so the bits are those of one pass per lag, and only
// the latency of the serial adds is shared. The remaining lags range over the
// lag-shifted sub-slice x[j:], which pairs each element with x[i], the same
// product in the same order as the C's x[i]*x[i-j].
//
// The product carries a float64() barrier so gc does not fuse it into an FMADDD
// on arm64: the C reference is -ffp-contract=off, and the float64 autoc values
// feed TNS coefficients that are later cast to float32, so a fused sub-ulp drift
// is a latent architecture split (issue #79).
func Autocorr(x []float64, maxLag int, out []float64) {
	out = out[:maxLag+1]
	n, j := len(x), 0
	for ; j+3 <= maxLag && j+3 < n; j += 4 {
		// Lags j..j+3 in one pass over x[j+3:]; the first terms of the three
		// shorter lags come before it.
		s0, s1, s2, s3 := 1.0, 1.0, 1.0, 1.0
		s0 += float64(x[j] * x[0])
		s0 += float64(x[j+1] * x[1])
		s0 += float64(x[j+2] * x[2])
		s1 += float64(x[j+1] * x[0])
		s1 += float64(x[j+2] * x[1])
		s2 += float64(x[j+2] * x[0])
		rem := x[j+3:]
		lag := x[:len(rem)+3]
		for i, xi := range rem {
			l := lag[i : i+4 : i+4]
			s0 += float64(xi * l[3]) // no FMA
			s1 += float64(xi * l[2]) // no FMA
			s2 += float64(xi * l[1]) // no FMA
			s3 += float64(xi * l[0]) // no FMA
		}
		out[j], out[j+1], out[j+2], out[j+3] = s0, s1, s2, s3
	}
	for ; j <= maxLag; j++ {
		sum := 1.0
		if j <= n {
			rem := x[j:]
			for i, xi := range rem {
				sum += float64(xi * x[i]) // no FMA
			}
		}
		out[j] = sum
	}
}

// ComputeRefCoefs converts autocorrelation values to reflection coefficients
// with per-order prediction error. Mirrors libavcodec/lpc.c:compute_ref_coefs
// @ d09d5afc3a (float path: zero error denominators fall back to 1).
//
// errOut may be nil, as it is in the C (compute_ref_coefs is called with a
// NULL error pointer from ff_lpc_calc_ref_coefs).
//
// Every multiply-add carries a float64() barrier so gc does not fuse it into an
// FMADDD on arm64, for the same reason as Autocorr: these values become TNS
// coefficients cast to float32, and the C reference is -ffp-contract=off (#79).
func ComputeRefCoefs(autoc []float64, maxOrder int, ref, errOut []float64) {
	if maxOrder > MaxLPCOrder {
		panic("dsp: maxOrder exceeds MaxLPCOrder")
	}
	var gen0, gen1 [MaxLPCOrder]float64
	for i := range maxOrder {
		gen0[i] = autoc[i+1]
		gen1[i] = autoc[i+1]
	}
	err := autoc[0]
	den := err
	if den == 0 {
		den = 1
	}
	ref[0] = -gen1[0] / den
	err += float64(gen1[0] * ref[0]) // no FMA
	if errOut != nil {
		errOut[0] = err
	}
	for i := 1; i < maxOrder; i++ {
		for j := range maxOrder - i {
			gen1[j] = gen1[j+1] + float64(ref[i-1]*gen0[j]) // no FMA
			gen0[j] = float64(gen1[j+1]*ref[i-1]) + gen0[j] // no FMA
		}
		den = err
		if den == 0 {
			den = 1
		}
		ref[i] = -gen1[0] / den
		err += float64(gen1[0] * ref[i]) // no FMA
		if errOut != nil {
			errOut[i] = err
		}
	}
}

// RefToLPC converts reflection coefficients to direct-form LPC coefficients.
// Mirrors libavcodec/lpc_functions.h:compute_lpc_coefs @ d09d5afc3a with
// i=0, stride=0, fail=0, normalize=0, exactly as the TNS search calls it.
// The products r*b and r*f are rounded to float32 before the add, mirroring
// the C's explicit (LPC_TYPE_U) cast; without the conversions Go may fuse the
// mul+add into one FMA on arm64 and drift from the C oracle.
func RefToLPC(ref []float32, order int, lpc []float32) {
	ref = ref[:order]
	lpc = lpc[:order]
	for i := range order {
		r := -ref[i]
		lpc[i] = r
		for j := range (i + 1) >> 1 {
			f := lpc[j]
			b := lpc[i-1-j]
			lpc[j] = f + float32(r*b)
			lpc[i-1-j] = b + float32(r*f)
		}
	}
}

// hannWindows caches the weights hannWindow computes, indexed by region length.
// The encoder fits 14 lengths over both sample rates, none above 380, and
// computing the weights costs a cosine per sample pair. The cache is
// process-wide because the weights depend on nothing but the length: goroutines
// that race on a length store equal slices, and a stored slice is never written
// again. The first time a process meets a length it allocates the weights, about
// 1.5 KB at most for the encoder's lengths; after that nothing is allocated.
var hannWindows [1024 + 1]atomic.Pointer[[]float64]

// hannWindow returns the first n/2+1 weights of the length-n Hann window; the
// second half mirrors them. The slice is shared and read-only.
func hannWindow(n int) []float64 {
	cached := n < len(hannWindows)
	if cached {
		if w := hannWindows[n].Load(); w != nil {
			return *w
		}
	}
	w := make([]float64, n/2+1)
	for i := range w {
		w[i] = 0.5 - float64(0.5*fmath.Cos(2*math.Pi*float64(i)/float64(n-1))) // no FMA
	}
	if cached {
		hannWindows[n].Store(&w)
	}
	return w
}

// CalcRefCoefs mirrors libavcodec/lpc.c:ff_lpc_calc_ref_coefs_f
// @ d09d5afc3a: optional Hann window (rectangular when applyWindow is
// false; TNS uses rectangular for short blocks), double-precision
// autocorrelation, reflection coefficients. Returns signal/avg_err
// prediction gain (NaN when avg_err is zero). scratch must hold
// len(samples) float64.
func CalcRefCoefs(samples []float32, order int, ref []float64, applyWindow bool, scratch []float64) float64 {
	n := len(samples)
	if order > MaxLPCOrder {
		panic("dsp: order exceeds MaxLPCOrder")
	}
	scratch = scratch[:n]
	if applyWindow {
		for i, w := range hannWindow(n) {
			scratch[i] = w * float64(samples[i])
			scratch[n-1-i] = w * float64(samples[n-1-i])
		}
	} else {
		for i, v := range samples {
			scratch[i] = float64(v)
		}
	}
	var autoc [MaxLPCOrder + 1]float64
	Autocorr(scratch[:n], order, autoc[:order+1])
	signal := autoc[0]
	var errArr [MaxLPCOrder]float64
	ComputeRefCoefs(autoc[:], order, ref, errArr[:])
	avgErr := 0.0
	for i := range order {
		avgErr = (avgErr + errArr[i]) / 2
	}
	if avgErr == 0 {
		return math.NaN()
	}
	return signal / avgErr
}
