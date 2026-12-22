// SPDX-License-Identifier: LGPL-2.1-or-later

package mdct

import (
	"encoding/binary"
	"math"
	"math/bits"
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

// fftStageFuzzMax bounds the magnitudes FuzzFFTStageEquiv keeps, so that no sum
// overflows.
const fftStageFuzzMax = 1e300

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

// checkFFTStage runs the stage of f with the given span over re and im, in
// place, and asserts the result matches fftStageScalar bit for bit.
func checkFFTStage(t *testing.T, f *fft, span int, re, im []float64) {
	t.Helper()
	twRe, twIm := f.twRe[span-1:2*span-1], f.twIm[span-1:2*span-1]
	wantRe, wantIm := slices.Clone(re), slices.Clone(im)
	fftStage(re, im, span, twRe, twIm)
	fftStageScalar(wantRe, wantIm, span, twRe, twIm)
	for i := range wantRe {
		if math.Float64bits(re[i]) != math.Float64bits(wantRe[i]) || math.Float64bits(im[i]) != math.Float64bits(wantIm[i]) {
			t.Fatalf("span=%d i=%d: got (%x, %x), want (%x, %x)", span, i, re[i], im[i], wantRe[i], wantIm[i])
		}
	}
}

// TestFFTStageMatchesScalar compares the dispatched stage with the scalar one on
// every span the encoder's transforms use.
func TestFFTStageMatchesScalar(t *testing.T) {
	f := newFFT(fftStageN)
	for _, in := range fftStageInputs {
		t.Run(in.name, func(t *testing.T) {
			rng := rand.New(rand.NewSource(1))
			re, im := make([]float64, fftStageN), make([]float64, fftStageN)
			for span := 1; span < fftStageN; span <<= 1 {
				for i := range re {
					re[i], im[i] = in.draw(rng), in.draw(rng)
				}
				checkFFTStage(t, f, span, re, im)
			}
		})
	}
}

// FuzzFFTStageEquiv picks a stage and reads the rest of the input as
// little-endian float64 values, repeated to fill the buffers (a non-finite value
// or one above fftStageFuzzMax in magnitude reads as zero), and asserts the
// dispatched stage stays bit-identical to fftStageScalar. The seeds are short on
// purpose: with a full 8 KiB buffer the fuzzer spends its time minimizing.
func FuzzFFTStageEquiv(f *testing.F) {
	tab := newFFT(fftStageN)
	stages := uint8(bits.TrailingZeros(fftStageN))
	for _, in := range fftStageInputs {
		rng := rand.New(rand.NewSource(1))
		var data []byte
		for range 31 { // odd, so the repeats fall differently on the two halves
			data = binary.LittleEndian.AppendUint64(data, math.Float64bits(in.draw(rng)))
		}
		for stage := range stages {
			f.Add(stage, data)
		}
	}
	f.Fuzz(func(t *testing.T, stage uint8, data []byte) {
		vals := make([]float64, max(1, len(data)/8))
		for i := range len(data) / 8 {
			v := math.Float64frombits(binary.LittleEndian.Uint64(data[8*i:]))
			if math.Abs(v) <= fftStageFuzzMax { // false for NaN
				vals[i] = v
			}
		}
		re, im := make([]float64, fftStageN), make([]float64, fftStageN)
		for i := range re {
			re[i], im[i] = vals[2*i%len(vals)], vals[(2*i+1)%len(vals)]
		}
		checkFFTStage(t, tab, 1<<(stage%stages), re, im)
	})
}
