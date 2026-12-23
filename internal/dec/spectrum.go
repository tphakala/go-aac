// SPDX-License-Identifier: LGPL-2.1-or-later

package dec

import (
	"fmt"
	mbits "math/bits"

	"github.com/tphakala/go-aac/internal/bits"
	"github.com/tphakala/go-aac/internal/vlc"
)

// decodeSpectrum decodes spectral_data down to quantized integer
// coefficients, the fixed-point decoder's symbol level. Mirrors the
// USE_FIXED branches of decode_spectrum_and_dequant
// (libavcodec/aac/aacdec_proc_template.c @ d09d5afc3a). Dequantization
// (vector_pow43 + subband_scale) and the PNS noise fill are later phases;
// noise and intensity bands carry no spectral symbols.
//
// Every swb width in the offset tables is a positive multiple of 4, the
// invariant the C's do-while quad/pair loops rely on; the slice-bounded
// loops here consume identical codeword counts under that invariant.
//
// Like the C between OPEN_READER and CLOSE_READER, the band loops keep the bit
// position in a local: they take it and return it, and load one window per codeword,
// which covers the sign bits and escapes as well. It may run past the end of the
// buffer, where the window is zero. The Reader moves once, after the last band, and
// latches the overread then; on an error it does not move, and the caller drops it.
func decodeSpectrum(r *bits.Reader, sce *SCE, pulse *Pulse) error {
	ics := &sce.ICS
	coefs := &sce.QCoefs
	offsets := ics.SWBOffset
	for i := range coefs {
		coefs[i] = 0
	}

	buf, pos := r.Bytes(), r.Pos()
	coefBase := 0
	idx := 0
	for g := range ics.NumWindowGroups {
		gLen := ics.GroupLen[g]
		for i := 0; i < ics.MaxSFB; i, idx = i+1, idx+1 {
			cbtM1 := uint32(sce.BandType[idx]) - 1 // ZERO_BT wraps to 2^32-1
			offLen := int(offsets[i+1] - offsets[i])
			if cbtM1 >= NoiseBT-1 {
				// Zero, noise and intensity bands carry no coefficient bits.
				continue
			}
			tab := vlc.Spectral[cbtM1]
			for group := range gLen {
				cf := coefBase + group*128 + int(offsets[i])
				band := coefs[cf : cf+offLen]
				var err error
				switch cbtM1 >> 1 {
				case 0: // codebooks 1-2: signed quads
					pos, err = decodeSQuad(buf, pos, tab, band)
				case 1: // codebooks 3-4: unsigned quads with sign bits
					pos, err = decodeUQuad(buf, pos, tab, band)
				case 2: // codebooks 5-6: signed pairs
					pos, err = decodeSPair(buf, pos, tab, band)
				case 3, 4: // codebooks 7-10: unsigned pairs with sign bits
					pos, err = decodeUPair(buf, pos, tab, band)
				default: // codebook 11: escape pairs
					pos, err = decodeEscape(buf, pos, tab, band)
				}
				if err != nil {
					return err
				}
			}
		}
		coefBase += gLen << 7
	}
	r.Skip(pos - r.Pos())

	if pulse != nil {
		applyPulses(sce, pulse)
	}
	return nil
}

// decodeSQuad mirrors the case 0 loop with DEC_SQUAD
// (aacdec_proc_template.c / aacdec_fixed_dequant.h @ d09d5afc3a).
func decodeSQuad(buf []byte, pos int, tab *vlc.Table, out []int32) (int, error) {
	for ; len(out) >= 4; out = out[4:] {
		sym, n := tab.Lookup(bits.Window(buf, pos))
		if n == 0 {
			return 0, errSpectralCode()
		}
		pos += n
		out[0] = int32(sym&3) - 1
		out[1] = int32(sym>>2&3) - 1
		out[2] = int32(sym>>4&3) - 1
		out[3] = int32(sym>>6&3) - 1
	}
	return pos, nil
}

// decodeUQuad mirrors the case 1 loop with DEC_UQUAD @ d09d5afc3a. Bits 12 to 15 of
// the symbol flag the nonzero values, which are the ones with a sign bit.
func decodeUQuad(buf []byte, pos int, tab *vlc.Table, out []int32) (int, error) {
	for ; len(out) >= 4; out = out[4:] {
		w := bits.Window(buf, pos)
		sym, n := tab.Lookup(w)
		if n == 0 {
			return 0, errSpectralCode()
		}
		pos += n + int(sym>>8&15)
		sign := w << uint(n&63)
		nz := sym >> 12
		out[0] = negIf(int32(sym&3), sign)
		sign <<= nz & 1
		out[1] = negIf(int32(sym>>2&3), sign)
		sign <<= nz >> 1 & 1
		out[2] = negIf(int32(sym>>4&3), sign)
		sign <<= nz >> 2 & 1
		out[3] = negIf(int32(sym>>6&3), sign)
	}
	return pos, nil
}

// negIf returns -v if the top bit of sign is set, else v.
func negIf(v int32, sign uint64) int32 {
	m := int32(int64(sign) >> 63)
	return (v ^ m) - m
}

func errSpectralCode() error { return fmt.Errorf("%w: bad spectral code", ErrInvalidData) }

// decodeSPair mirrors the case 2 loop with DEC_SPAIR @ d09d5afc3a.
func decodeSPair(buf []byte, pos int, tab *vlc.Table, out []int32) (int, error) {
	for ; len(out) >= 2; out = out[2:] {
		sym, n := tab.Lookup(bits.Window(buf, pos))
		if n == 0 {
			return 0, errSpectralCode()
		}
		pos += n
		out[0] = int32(sym&15) - 4
		out[1] = int32(sym>>4&15) - 4
	}
	return pos, nil
}

// decodeUPair mirrors the case 3/4 loop with DEC_UPAIR @ d09d5afc3a. The sign bit
// of the second value follows that of the first one if both are nonzero.
func decodeUPair(buf []byte, pos int, tab *vlc.Table, out []int32) (int, error) {
	for ; len(out) >= 2; out = out[2:] {
		w := bits.Window(buf, pos)
		sym, n := tab.Lookup(w)
		if n == 0 {
			return 0, errSpectralCode()
		}
		nnz := int(sym >> 8 & 15)
		pos += n + nnz
		sign := w << uint(n&63)
		out[0] = negIf(int32(sym&15), sign)
		out[1] = negIf(int32(sym>>4&15), sign<<(uint(nnz)>>1&1))
	}
	return pos, nil
}

// decodeEscape mirrors the default (ESC) loop @ d09d5afc3a: N leading
// ones, a zero, then N+4 explicit bits; total escape length must stay
// under 22 bits, so N > 8 is invalid data. One window holds a whole pair: a
// codeword of at most 12 bits, two signs and two escapes of 21 bits are 56 bits.
func decodeEscape(buf []byte, pos int, tab *vlc.Table, out []int32) (int, error) {
	for ; len(out) >= 2; out = out[2:] {
		w := bits.Window(buf, pos)
		sym, n := tab.Lookup(w)
		if n == 0 {
			return 0, errSpectralCode()
		}
		pos += n
		if sym == 0 {
			out[0] = 0
			out[1] = 0
			continue
		}
		nnz := sym >> 12
		pos += int(nnz)
		sign := w << uint(n&63)
		w = sign << (nnz & 3)
		for j := range 2 {
			v := int32(sym >> (4 * j) & 15)
			if sym>>(8+j)&1 != 0 {
				b := mbits.LeadingZeros64(^w)
				if b > 8 {
					return 0, fmt.Errorf("%w: spectral data ESC overflow",
						ErrInvalidData)
				}
				v = int32(1)<<(b+4) + int32(w<<uint(b+1)>>uint(60-b))
				w <<= uint(2*b+5) & 63
				pos += 2*b + 5
			}
			out[j] = negIf(v, sign)
			if v != 0 {
				sign <<= 1
			}
		}
	}
	return pos, nil
}

// applyPulses adds pulse amplitudes to the quantized coefficients.
// Mirrors the USE_FIXED pulse block of decode_spectrum_and_dequant
// @ d09d5afc3a, including its exact sign convention (a zero coefficient
// becomes -amp).
func applyPulses(sce *SCE, pulse *Pulse) {
	offsets := sce.ICS.SWBOffset
	idx := 0
	for i := range pulse.NumPulse {
		co := sce.QCoefs[pulse.Pos[i]]
		for int(offsets[idx+1]) <= pulse.Pos[i] {
			idx++
		}
		if sce.BandType[idx] != NoiseBT && sce.SF[idx] != 0 {
			ico := int32(-pulse.Amp[i])
			if co != 0 {
				if co > 0 {
					ico = co - ico
				} else {
					ico = co + ico
				}
			}
			sce.QCoefs[pulse.Pos[i]] = ico
		}
	}
}
