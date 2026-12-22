// SPDX-License-Identifier: LGPL-2.1-or-later

package mdct

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"testing"
)

// This file gates the dispatched fftStage bitwise against fftStageScalar, and
// fft.transform against the scalar stages run in sequence, in float64. Nothing
// downstream can stand in for it: MDCT.Transform rounds to float32 at the end,
// so an FFT that fuses its multiply-adds passes every MDCT golden and
// TestEncoderArchDeterminism.
//
// It carries no build tag: under -tags noasm fftStage is the scalar itself and
// the comparison is trivially true, so the default and SIMD_DISABLE lanes are
// the ones that test the SIMD stage. All values stay finite, since the encoder
// rejects non-finite PCM and NaN payload bits are not part of the contract.

// fftStageFFTs are the FFTs behind the 1024-point and the 128-point MDCT.
var fftStageFFTs = []*fft{newFFT(512), newFFT(64)}

// fftStageInputs draws the element values. Each class catches a defect the other
// two miss: a fused multiply-add (wide), a span-1 shortcut that skips the
// multiply by the twiddle (1, -0) (signed zeros), and a flush of subnormals to
// zero (subnormal).
var fftStageInputs = []struct {
	name string
	draw func(*rand.Rand) float64
}{
	{"wide", func(r *rand.Rand) float64 {
		return (r.Float64()*2 - 1) * math.Ldexp(1, r.Intn(100)-50)
	}},
	{"signed zeros", func(r *rand.Rand) float64 {
		return math.Copysign(0, float64(r.Intn(2))-0.5)
	}},
	{"subnormal", func(r *rand.Rand) float64 {
		return float64(r.Intn(2001)-1000) * math.SmallestNonzeroFloat64
	}},
}

// checkFFTStages asserts, for each FFT of the encoder and over seeded values from
// draw, that fftStage writes the same bits as fftStageScalar on every span, and
// that transform writes the same bits as those scalar stages in sequence. Only
// the second check sees a primitive that merges stages, because it replaces the
// loop in transform and not fftStage.
func checkFFTStages(t *testing.T, draw func(*rand.Rand) float64, seed int64) {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	for _, f := range fftStageFFTs {
		re, im := make([]float64, f.n), make([]float64, f.n)
		fill := func() (copyRe, copyIm []float64) {
			for i := range re {
				re[i], im[i] = draw(rng), draw(rng)
			}
			return slices.Clone(re), slices.Clone(im)
		}
		for span := 1; span < f.n; span <<= 1 {
			wantRe, wantIm := fill()
			twRe, twIm := f.twiddles(span)
			fftStage(re, im, span, twRe, twIm)
			fftStageScalar(wantRe, wantIm, span, twRe, twIm)
			requireSameBits(t, fmt.Sprintf("n=%d span=%d", f.n, span), re, im, wantRe, wantIm)
		}
		wantRe, wantIm := fill()
		f.transform(re, im)
		for span := 1; span < f.n; span <<= 1 {
			twRe, twIm := f.twiddles(span)
			fftStageScalar(wantRe, wantIm, span, twRe, twIm)
		}
		requireSameBits(t, fmt.Sprintf("n=%d transform", f.n), re, im, wantRe, wantIm)
	}
}

func requireSameBits(t *testing.T, what string, re, im, wantRe, wantIm []float64) {
	t.Helper()
	for i := range wantRe {
		if math.Float64bits(re[i]) != math.Float64bits(wantRe[i]) || math.Float64bits(im[i]) != math.Float64bits(wantIm[i]) {
			t.Fatalf("%s i=%d: got (%x, %x), want (%x, %x)", what, i, re[i], im[i], wantRe[i], wantIm[i])
		}
	}
}

func TestFFTStageMatchesScalar(t *testing.T) {
	for _, in := range fftStageInputs {
		t.Run(in.name, func(t *testing.T) { checkFFTStages(t, in.draw, 1) })
	}
}

// FuzzFFTStageEquiv is TestFFTStageMatchesScalar over fuzzed seeds.
func FuzzFFTStageEquiv(f *testing.F) {
	for class := range fftStageInputs {
		f.Add(uint8(class), int64(2)) // seed 1 is the test's
	}
	f.Fuzz(func(t *testing.T, class uint8, seed int64) {
		checkFFTStages(t, fftStageInputs[int(class)%len(fftStageInputs)].draw, seed)
	})
}
