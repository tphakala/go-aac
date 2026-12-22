// SPDX-License-Identifier: LGPL-2.1-or-later

package mdct

import (
	"math"
	"math/rand"
	"slices"
	"testing"
)

// This file gates the dispatched fftStage bitwise against fftStageScalar, in
// float64. Nothing downstream can stand in for it: the transform rounds to
// float32 at the end, so a stage that fuses its multiply-adds passes every MDCT
// golden and TestEncoderArchDeterminism.
//
// It carries no build tag: under -tags noasm fftStage is the scalar itself and
// the comparison is trivially true, so the default and SIMD_DISABLE lanes are
// the ones that test the SIMD stage. All values stay finite, since the encoder
// rejects non-finite PCM and NaN payload bits are not part of the contract.

// fftStageN is the FFT size behind the 1024-point MDCT. Its spans, 1 to 256,
// include all those of the 64-point FFT behind the 128-point MDCT.
const fftStageN = 512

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

// checkFFTStages asserts that fftStage writes the same bits as fftStageScalar on
// every span the encoder's transforms use, over seeded values from draw.
func checkFFTStages(t *testing.T, f *fft, draw func(*rand.Rand) float64, seed int64) {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	re, im := make([]float64, fftStageN), make([]float64, fftStageN)
	for span := 1; span < fftStageN; span <<= 1 {
		for i := range re {
			re[i], im[i] = draw(rng), draw(rng)
		}
		wantRe, wantIm := slices.Clone(re), slices.Clone(im)
		twRe, twIm := f.twiddles(span)
		fftStage(re, im, span, twRe, twIm)
		fftStageScalar(wantRe, wantIm, span, twRe, twIm)
		for i := range wantRe {
			if math.Float64bits(re[i]) != math.Float64bits(wantRe[i]) || math.Float64bits(im[i]) != math.Float64bits(wantIm[i]) {
				t.Fatalf("span=%d i=%d: got (%x, %x), want (%x, %x)", span, i, re[i], im[i], wantRe[i], wantIm[i])
			}
		}
	}
}

func TestFFTStageMatchesScalar(t *testing.T) {
	f := newFFT(fftStageN)
	for _, in := range fftStageInputs {
		t.Run(in.name, func(t *testing.T) { checkFFTStages(t, f, in.draw, 1) })
	}
}

// FuzzFFTStageEquiv is TestFFTStageMatchesScalar over fuzzed seeds.
func FuzzFFTStageEquiv(f *testing.F) {
	tab := newFFT(fftStageN)
	for class := range fftStageInputs {
		f.Add(uint8(class), int64(1))
	}
	f.Fuzz(func(t *testing.T, class uint8, seed int64) {
		checkFFTStages(t, tab, fftStageInputs[int(class)%len(fftStageInputs)].draw, seed)
	})
}
