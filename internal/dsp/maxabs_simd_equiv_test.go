// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm

package dsp

import (
	"math"
	"math/rand"
	"testing"
)

// checkMaxAbs requires the dispatched MaxAbs to return maxAbsScalar's bits.
func checkMaxAbs(t *testing.T, x []float32) {
	t.Helper()
	got, want := MaxAbs(x), maxAbsScalar(x)
	if math.Float32bits(got) != math.Float32bits(want) {
		t.Fatalf("n %d: MaxAbs = %v, want %v", len(x), got, want)
	}
}

// TestMaxAbsMatchesScalar puts the peak, of either sign, at every position of
// slices around the SIMD widths and at the ends of the two window lengths the
// encoder scans, so a lane or tail the kernel skips fails.
func TestMaxAbsMatchesScalar(t *testing.T) {
	for _, n := range []int{0, 1, 4, 7, 8, 9, 15, 16, 17, 31, 32, 33, 65, 256, 2048} {
		x := make([]float32, n)
		checkMaxAbs(t, x)
		for i := range x {
			for _, peak := range []float32{0.96, -0.96} {
				x[i] = peak
				checkMaxAbs(t, x)
			}
			x[i] = negZero32
		}
	}
}

// FuzzMaxAbsEquiv drives length and content beyond the fixed sweep. Finite
// inputs only: the primitive's NaN handling differs per backend, and the encoder
// rejects non-finite PCM.
func FuzzMaxAbsEquiv(f *testing.F) {
	f.Add(2048, int64(1))
	f.Add(256, int64(2))
	f.Add(7, int64(3))
	f.Fuzz(func(t *testing.T, nArg int, seed int64) {
		rng := rand.New(rand.NewSource(seed))
		x := make([]float32, modRange(nArg, 2048))
		for i := range x {
			x[i] = randFinite32(rng)
		}
		checkMaxAbs(t, x)
	})
}
