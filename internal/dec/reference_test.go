// SPDX-License-Identifier: LGPL-2.1-or-later

package dec

import (
	"fmt"

	"github.com/tphakala/go-aac/internal/tables"
)

// The reference versions of the decoder steps that production code fuses. Each
// follows the C one step at a time and shares no code with the version it checks.
// subbandScale, the reference for the scaling in dequantBand, is production code:
// intensity stereo uses it.

// refReader reads one bit at a time. Bits past the end are zero, and reading one
// sets over, like the C reader in its padding.
type refReader struct {
	buf  []byte
	pos  int
	over bool
}

func (r *refReader) bit() int32 {
	if r.pos >= 8*len(r.buf) {
		r.over = true
		return 0
	}
	b := r.buf[r.pos>>3] >> (7 - r.pos&7) & 1
	r.pos++
	return int32(b)
}

// refCodes maps a codeword with a leading one bit to its symbol, per codebook.
var refCodes = func() (m [11]map[uint32]uint32) {
	for cb := range m {
		m[cb] = map[uint32]uint32{}
		for j, n := range tables.SpectralBits[cb] {
			m[cb][1<<n|uint32(tables.SpectralCodes[cb][j])] = uint32(tables.CodebookVectorIdx[cb][j])
		}
	}
	return m
}()

// refCode reads one codeword of codebook cb. Every codebook is a complete prefix
// code (vlc.TestCodebooksComplete), so any input has one.
func refCode(r *refReader, cb int) uint32 {
	for code := uint32(1); ; {
		code = code<<1 | uint32(r.bit())
		if sym, ok := refCodes[cb-1][code]; ok {
			return sym
		}
	}
}

// refBand decodes one band with codebook cb (1 to 11): codeword, sign bits of the
// nonzero values, then the escapes (decode_spectrum_and_dequant,
// aacdec_proc_template.c @ d09d5afc3a).
func refBand(r *refReader, cb int, out []int32) error {
	dim, width, bias := 4, 2, int32(0)
	if cb >= 5 {
		dim, width = 2, 4
	}
	switch cb {
	case 1, 2:
		bias = 1
	case 5, 6:
		bias = 4
	}
	for ; len(out) >= dim; out = out[dim:] {
		sym := refCode(r, cb)
		var neg, esc [4]bool
		for j := range dim {
			v := int32(sym>>(j*width)) & (1<<width - 1)
			esc[j] = cb == 11 && sym>>(8+j)&1 != 0
			neg[j] = bias == 0 && (v != 0 || esc[j]) && r.bit() != 0
		}
		for j := range dim {
			v := int32(sym>>(j*width))&(1<<width-1) - bias
			if esc[j] {
				n := 4
				for r.bit() != 0 {
					n++
					if n > 12 {
						return fmt.Errorf("%w: spectral data ESC overflow", ErrInvalidData)
					}
				}
				v = 1
				for range n {
					v = v<<1 | r.bit()
				}
			}
			if neg[j] {
				v = -v
			}
			out[j] = v
		}
	}
	return nil
}

// vectorPow43 mirrors vector_pow43 (aacdec_fixed_dequant.h:37-49 @ d09d5afc3a).
func vectorPow43(dst, src []int32) {
	for i, x := range src {
		if x < 0 {
			dst[i] = -tables.CbrtTabFixed[-x&8191]
		} else {
			dst[i] = tables.CbrtTabFixed[x&8191]
		}
	}
}

// clipOutput mirrors clip_output (aacdec_dsp_template.c:604-617, USE_FIXED branch
// @ d09d5afc3a) for one sample: av_clip64(v*128, INT32_MIN, INT32_MAX-0x8000) +
// 0x8000. The S16 sample is the result shifted right by 16.
func clipOutput(v int32) int32 {
	return int32(min(max(int64(v)*128, -1<<31), 1<<31-1-0x8000) + 0x8000)
}
