// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm && (amd64 || arm64)

package tx

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"testing"

	"github.com/tphakala/simd/cpu"
)

// checkIMDCT requires Transform to write the same samples with and without the
// kernels.
func checkIMDCT(t *testing.T, m *IMDCT, in []int32) {
	t.Helper()
	got, want := make([]int32, m.n), make([]int32, m.n)
	m.Transform(got, in)
	ok := imdctKernelOK
	imdctKernelOK = false
	m.Transform(want, in)
	imdctKernelOK = ok
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("n %d sample %d: got %d, want %d", m.n, i, got[i], want[i])
		}
	}
}

// TestIMDCTKernelsMatchScalar runs every length NewIMDCT takes over single
// impulses, which show a swapped or skipped lane, random values, and pinned ones: the
// ends of the int32 range, where the butterflies wrap, and +-2^30, whose product with
// an odd twiddle lies exactly between two results.
func TestIMDCTKernelsMatchScalar(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	pinned := []int32{math.MinInt32, math.MinInt32 + 1, math.MaxInt32, 0, 1 << 30, -1 << 30}
	for n := 64; n <= 1024; n *= 2 {
		m := NewIMDCT(n, 1)
		in := make([]int32, n)
		for i := range in {
			in[i] = math.MinInt32
			checkIMDCT(t, m, in)
			in[i] = 0
		}
		for i := range in {
			in[i] = math.MinInt32
		}
		checkIMDCT(t, m, in)
		for range 200 {
			for i := range in {
				in[i] = pinned[r.IntN(len(pinned))]
			}
			checkIMDCT(t, m, in)
			for i := range in {
				in[i] = int32(r.Uint32())
			}
			checkIMDCT(t, m, in)
		}
	}
}

// TestIMDCTRunsKernels requires the kernels wherever the CPU has them (AVX2, NEON,
// never under SIMD_DISABLE), and each of the five dispatches to reach its own. A
// table cut short tells them apart: the scalar loop checks its index against the
// length and panics, the kernel reads on, inside the full table. A scalar loop that
// stops at the length, or a length check ahead of a dispatch, needs another way.
func TestIMDCTRunsKernels(t *testing.T) {
	want := runtime.GOARCH == "amd64" && cpu.X86.AVX2 || runtime.GOARCH == "arm64" && cpu.ARM64.NEON
	if imdctKernelOK != want {
		t.Fatalf("kernels available = %v, want %v", imdctKernelOK, want)
	}
	m := NewIMDCT(64, 1)
	m.m, m.exp = m.m[:31:31], m.exp[:63:63]
	tabs := srTabs
	t.Cleanup(func() { srTabs = tabs })
	srTabs[0], srTabs[1] = tabs[0][:1:1], tabs[1][:3:3]
	tab32 := srTab(32)
	for _, tc := range []struct {
		name string
		run  func()
	}{
		{"preRotate", func() { m.preRotate(m.z, make([]int32, 64)) }},
		{"fft8", func() { fft8(make([]complex32, 8)) }},
		{"fft16", func() { fft16(make([]complex32, 16)) }},
		{"srCombine", func() { srCombine(make([]complex32, 32), tab32[:8:8], 4) }},
		{"postRotate", func() { m.postRotate(make([]int32, 64), m.z) }},
	} {
		if ran := !panics(tc.run); ran != want {
			t.Errorf("%s: kernel ran = %v, want %v", tc.name, ran, want)
		}
	}
}

// FuzzIMDCTEquiv compares the two decoder transforms with and without the kernels.
func FuzzIMDCTEquiv(f *testing.F) {
	long, short := NewIMDCT(1024, 1.0/1024*128), NewIMDCT(128, 1)
	f.Add([]byte{0, 0, 0, 0x80})
	f.Add(slices.Repeat([]byte{0xff, 0xff, 0xff, 0x7f, 1, 0, 0, 0x80}, 5))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 4 {
			return
		}
		in := make([]int32, 1024)
		for i := range in {
			in[i] = int32(binary.LittleEndian.Uint32(data[4*(i%(len(data)/4)):]))
		}
		checkIMDCT(t, long, in)
		checkIMDCT(t, short, in[:128])
	})
}
