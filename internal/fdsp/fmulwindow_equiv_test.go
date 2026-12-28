// SPDX-License-Identifier: LGPL-2.1-or-later

package fdsp

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// FuzzVectorFmulWindowEquiv compares the dispatched VectorFmulWindow with
// vectorFmulWindowScalar for the two sizes the decoder uses. The fuzz input is read
// as little-endian int32 for src0, src1 and the window, repeated when it is too
// short. The seeds are random values and the lowest int32 everywhere, whose sums
// wrap. Under -tags noasm the two are the same function.
func FuzzVectorFmulWindowEquiv(f *testing.F) {
	rng := rand.New(rand.NewPCG(1, 2))
	random := make([]byte, 4*4*512)
	lowest := make([]byte, 4)
	for i := 0; i < len(random); i += 4 {
		binary.LittleEndian.PutUint32(random[i:], rng.Uint32())
	}
	binary.LittleEndian.PutUint32(lowest, 1<<31)
	for _, long := range []bool{false, true} {
		f.Add(long, random)
		f.Add(long, lowest)
	}
	f.Fuzz(func(t *testing.T, long bool, data []byte) {
		n := 64
		if long {
			n = 512
		}
		// The slices are longer than the n and 2n samples in use, the window too, so
		// that a kernel that takes its size from them and not from n fails.
		in := make([]int32, 4*n+8)
		if len(data) >= 4 {
			for i := range in {
				in[i] = int32(binary.LittleEndian.Uint32(data[i%(len(data)/4)*4:]))
			}
		}
		got, want := make([]int32, 2*n+8), make([]int32, 2*n+8)
		for i := range got {
			got[i], want[i] = math.MaxInt32, math.MaxInt32
		}
		VectorFmulWindow(got, in, in[n:], in[2*n:], n)
		vectorFmulWindowScalar(want, in, in[n:], in[2*n:], n)
		if !slices.Equal(got, want) {
			t.Fatalf("n %d: got %v, want %v", n, got, want)
		}
	})
}
