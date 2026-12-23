// SPDX-License-Identifier: LGPL-2.1-or-later

package coder

import (
	"bytes"
	"encoding/binary"
	"slices"
	"testing"

	gbits "github.com/tphakala/go-aac/internal/bits"
	"github.com/tphakala/go-aac/internal/dsp"
)

func TestQuantizeAndEncodeBandMatchesC(t *testing.T) {
	raw := loadU8(t, "qeb_bytes.bin")
	state := uint32(0x1f2e3d4c)
	var c Coder
	off := 0
	for cb := 1; cb <= 11; cb++ {
		in := quantizeSearchCoeffs(&state, cb, 32)
		nbits := int32(binary.LittleEndian.Uint32(raw[off:]))
		nbytes := int32(binary.LittleEndian.Uint32(raw[off+4:]))
		want := raw[off+8 : off+8+int(nbytes)]
		off += 8 + int(nbytes)

		pb := gbits.NewWriter(make([]byte, 0, 512))
		c.QuantizeAndEncodeBand(pb, in, ScaleOnePos, cb, 120.0, false)
		if int32(pb.Count()) != nbits {
			t.Errorf("cb %d: bits %d, want %d", cb, pb.Count(), nbits)
		}
		got := pb.Flush()
		if !bytes.Equal(got, want) {
			t.Errorf("cb %d: bytes differ\n got %x\nwant %x", cb, got, want)
		}
	}
}

// TestBandSweepMatchesC checks the section bit counts and the written bits of
// 96-wide bands against the C across every codebook, six scalefactors and both
// rounding modes, on spectra that sit on the edges of the quantizer: magnitudes
// a few ulps either side of 15, 16 and 17 (16 is the escape codeword), the 8191
// escape clamp and the clipped escape. tools/cquant describes the records.
func TestBandSweepMatchesC(t *testing.T) {
	fx := openFixture(t, "band_sweep.bin")
	var c Coder
	in, scaled := make([]float32, 96), make([]float32, 96)
	for fx.off < len(fx.buf) {
		sf := int(fx.i32())
		for i := range in {
			in[i] = fx.f32()
		}
		dsp.AbsPow34(scaled, in)
		var want [CBTotAll]int
		for cb := 1; cb <= EscBT; cb++ {
			want[cb] = int(fx.i32())
		}
		for startcb := 1; startcb <= EscBT; startcb++ {
			var got [CBTotAll]int
			c.sectionBits(&got, in, scaled, sf, startcb)
			if !slices.Equal(got[startcb:], want[startcb:]) {
				t.Errorf("sf %d: section bits from codebook %d are %v, want %v", sf, startcb, got[startcb:], want[startcb:])
			}
		}
		for cb := 1; cb <= EscBT; cb++ {
			for _, rtz := range []bool{false, true} {
				nbits, nbytes := int(fx.i32()), int(fx.i32())
				want := fx.buf[fx.off : fx.off+nbytes]
				fx.off += nbytes
				pb := gbits.NewWriter(nil)
				c.QuantizeAndEncodeBand(pb, in, sf, cb, 1, rtz)
				if pb.Count() != nbits {
					t.Errorf("sf %d cb %d rtz %v: wrote %d bits, want %d", sf, cb, rtz, pb.Count(), nbits)
				}
				if got := pb.Flush(); !bytes.Equal(got, want) {
					t.Errorf("sf %d cb %d rtz %v: bytes differ\n got %x\nwant %x", sf, cb, rtz, got, want)
				}
			}
		}
	}
}
