// SPDX-License-Identifier: LGPL-2.1-or-later

package coder

import (
	"strconv"
	"testing"

	gbits "github.com/tphakala/go-aac/internal/bits"
	"github.com/tphakala/go-aac/internal/fmath"
)

// TestQuantizeAndEncodeBandWritesWholeBand pins that a band is written in full
// at the largest coefficients and lambda the encoder allows (1e16 and 65536),
// where its rate-distortion cost overflows float32 part way through. At the lower
// scalefactor the quantized values also pass 1<<31, where every escape still has
// to be the largest one; that takes a 64-bit int.
func TestQuantizeAndEncodeBandWritesWholeBand(t *testing.T) {
	in := make([]float32, 96)
	for i := range in {
		in[i] = 9e15
	}
	var c Coder
	for _, scaleIdx := range []int{160, ScaleOnePos} {
		if scaleIdx == ScaleOnePos && strconv.IntSize < 64 {
			continue
		}
		want := 0
		c.quantizeBandCost(in, nil, scaleIdx, EscBT, 0, fmath.Inf32(), &want, nil)
		pb := gbits.NewWriter(nil)
		c.QuantizeAndEncodeBand(pb, in, scaleIdx, EscBT, 65536, false)
		if pb.Count() != want {
			t.Errorf("scalefactor %d: wrote %d bits of a %d-bit band", scaleIdx, pb.Count(), want)
		}
	}
}
