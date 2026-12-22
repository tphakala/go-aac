// SPDX-License-Identifier: LGPL-2.1-or-later

package mdct

import (
	"math/rand"
	"strconv"
	"testing"
)

// BenchmarkTransform times the two transform sizes the encoder uses. Run it with
// -tags noasm as well to compare the SIMD stage with the scalar one.
func BenchmarkTransform(b *testing.B) {
	for _, n := range []int{1024, 128} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			rng := rand.New(rand.NewSource(1))
			src := make([]float32, 2*n)
			for i := range src {
				src[i] = rng.Float32()*2 - 1
			}
			dst := make([]float32, n)
			m := New(n, 32768)
			for b.Loop() {
				m.Transform(dst, src)
			}
		})
	}
}
