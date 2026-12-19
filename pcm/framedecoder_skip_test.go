// SPDX-License-Identifier: LGPL-2.1-or-later

package pcm

import (
	"bytes"
	"slices"
	"testing"
)

// groupedNoiseUnit is a raw mono 48 kHz access unit whose PNS bands sit in
// window groups longer than one, which no corpus stream has. In bit order: an
// SCE with tag 0 and global_gain 150; ics_info with eight short windows, a sine
// window, max_sfb 3 and grouping bits 1101011 (groups of 3, 2 and 3); one
// section per group giving all three bands codebook 13 (noise); a 9-bit noise
// energy and eight zero deltas; no pulse, TNS or gain control; END.
var groupedNoiseUnit = []byte{0x01, 0x2c, 0x87, 0xaf, 0x5e, 0xbd, 0x70, 0x00, 0x01, 0xc0}

// skipStreams returns streams that carry PNS: each corpus stream as ADTS frames
// and as raw units, and groupedNoiseUnit repeated. pns_m48_24k is mono,
// is_s22_48k_fast is stereo with M/S, and goenc_s48_128k has PNS in channel 1
// while the two channels use different window layouts.
func skipStreams(t *testing.T) []recoveryStream {
	t.Helper()
	names := []string{"pns_m48_24k", "is_s22_48k_fast", "goenc_s48_128k"}
	out := make([]recoveryStream, 0, 2*len(names)+1)
	for _, name := range names {
		stream := loadStream(t, name)
		frames := splitADTSFrames(t, stream)
		out = append(out,
			recoveryStream{name: "adts_" + name, frames: frames, mk: NewADTSDecoder},
			recoveryStream{name: "raw_" + name, frames: splitADTS(t, stream), mk: rawDecoders(t, rawASC(frames[0]))})
	}
	return append(out, recoveryStream{
		name:   "raw_grouped_short",
		frames: slices.Repeat([][]byte{groupedNoiseUnit}, 24),
		mk:     rawDecoders(t, []byte{0x11, 0x88}), // AAC-LC, 48 kHz, mono
	})
}

// TestFrameDecoderSkipFrameMatchesLinearDecode seeks to every seventh unit n by
// skipping the units before it, then decodes four units. Unit n has no overlap
// from the unit before it, so the match with the linear decode starts at n+1.
// Three decoders run side by side:
//   - seek resets and skips from the start of the stream;
//   - forward never resets and skips on from where it last decoded, which must
//     give the same bytes as seek, unit n included;
//   - cold resets and does not skip, the control that must differ somewhere, or
//     the stream could not show a wrong PNS state.
func TestFrameDecoderSkipFrameMatchesLinearDecode(t *testing.T) {
	for _, s := range skipStreams(t) {
		t.Run(s.name, func(t *testing.T) {
			linear := make([][]byte, len(s.frames))
			ref := s.mk()
			for i := range s.frames {
				linear[i] = decodeUnit(t, ref, s.frames, i)
			}
			seek, forward, cold := s.mk(), s.mk(), s.mk()
			pos, coldDiffers := 0, false
			for n := 1; n+4 <= len(s.frames); n += 7 {
				for _, d := range []*FrameDecoder{seek, cold} {
					if err := d.Reset(); err != nil {
						t.Fatal(err)
					}
				}
				skipUnits(t, seek, s.frames[:n])
				skipUnits(t, forward, s.frames[pos:n])
				pos = n + 4
				for i := n; i < pos; i++ {
					got := decodeUnit(t, seek, s.frames, i)
					if !bytes.Equal(decodeUnit(t, forward, s.frames, i), got) {
						t.Errorf("skip to %d, unit %d: forward skip differs from Reset and skip", n, i)
					}
					noSkip := decodeUnit(t, cold, s.frames, i)
					if i == n {
						continue // no overlap from the unit before
					}
					if !bytes.Equal(got, linear[i]) {
						t.Errorf("skip to %d, unit %d: differs from the linear decode", n, i)
					}
					coldDiffers = coldDiffers || !bytes.Equal(noSkip, linear[i])
				}
			}
			if !coldDiffers {
				t.Error("a seek without SkipFrame matched the linear decode, so this stream cannot show a wrong PNS state")
			}
		})
	}
}

func decodeUnit(t *testing.T, d *FrameDecoder, units [][]byte, i int) []byte {
	t.Helper()
	out, _, err := d.DecodeFrame(nil, units[i])
	if err != nil {
		t.Fatalf("decode unit %d: %v", i, err)
	}
	return out
}

func skipUnits(t *testing.T, d *FrameDecoder, units [][]byte) {
	t.Helper()
	for i, au := range units {
		if err := d.SkipFrame(au); err != nil {
			t.Fatalf("skip unit %d of %d: %v", i, len(units), err)
		}
	}
}
