// SPDX-License-Identifier: LGPL-2.1-or-later

package coder

import "testing"

// TestIntensityErrorCancellingChannels asks for the error of a phase in which the
// channels cancel but for one line, so far down that the ratio of the energies is past
// the range of float32. The scale of the downmix is then infinite and its cancelled
// lines are NaN, which used to index past the codebook tables. A NaN for the second
// phase also keeps SearchForIS from taking the first.
func TestIntensityErrorCancellingChannels(t *testing.T) {
	for _, size := range []uint8{4, 16} {
		for _, phase := range []int{-1, 1} {
			cpe := &ChannelElement{}
			var psy [128]PsyBand
			psy[0].Threshold = 1
			for ch := range cpe.Ch {
				sce := &cpe.Ch[ch]
				sce.ICS.GroupLen[0] = 1
				sce.ICS.SwbSizes = []uint8{size}
				sce.SfIdx[0], sce.BandType[0] = 160, EscBT
				for i := range size {
					sce.Coeffs[i] = 1000
				}
			}
			for i := range size {
				cpe.Ch[1].Coeffs[i] *= float32(-phase)
			}
			const residue = 1e-19
			cpe.Ch[0].Coeffs[1], cpe.Ch[1].Coeffs[1] = residue, 0
			ener0 := float32(size-1) * 1000 * 1000
			c := Coder{Cache: new(BandCostCache)}
			e := c.isEncodingErr(cpe, &psy, &psy, 120, 0, 0, 0, ener0, ener0, residue*residue, phase)
			if e.pass || e.err == e.err {
				t.Errorf("size %d, phase %d: pass %v, error %v, want false and the NaN of the C", size, phase, e.pass, e.err)
			}
		}
	}
}
