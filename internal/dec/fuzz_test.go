// SPDX-License-Identifier: LGPL-2.1-or-later

package dec

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tphakala/go-aac/internal/bits"
)

// FuzzParseADTS asserts the ADTS header parser never panics and never
// accepts a buffer without the 12-bit syncword.
func FuzzParseADTS(f *testing.F) {
	f.Add([]byte{0xff, 0xf1, 0x4c, 0x80, 0x0d, 0x3f, 0xfc})
	f.Add([]byte{0xff, 0xf9, 0x50, 0x40, 0x01, 0x7f, 0xfc, 0xde, 0xad})
	// CRC-present header (protection_absent == 0) carries two extra bytes.
	f.Add([]byte{0xff, 0xf0, 0x4c, 0x80, 0x0d, 0x3f, 0xfc, 0x00, 0x00})
	// A reserved sample_frequency_index (13) the parser must reject. 0x74 keeps
	// the AAC-LC profile bits and encodes index 13 (0x6c would be index 11, a
	// valid rate that does not exercise the reject path).
	f.Add([]byte{0xff, 0xf1, 0x74, 0x80, 0x0d, 0x3f, 0xfc})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		h, err := ParseADTS(bits.NewReader(data))
		if err == nil {
			if len(data) < 2 || data[0] != 0xff || data[1]&0xf0 != 0xf0 {
				t.Fatal("accepted input without the 12-bit ADTS syncword")
			}
			if h.FrameLength < adtsHeaderSize {
				t.Fatalf("accepted frame length %d", h.FrameLength)
			}
			if h.SampleRate == 0 {
				t.Fatal("accepted zero sample rate")
			}
		}
	})
}

// FuzzParseASC asserts the AudioSpecificConfig parser never panics and
// only configures AAC-LC with 1..2 channels.
func FuzzParseASC(f *testing.F) {
	f.Add([]byte{0x11, 0x90})
	f.Add([]byte{0x12, 0x10})
	f.Add([]byte{0x2b, 0x92, 0x08, 0x00}) // explicit SBR wrapper
	f.Add([]byte{0xea, 0x12, 0x08})       // explicit PS wrapper
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		c, err := ParseASC(data)
		if err == nil {
			if c.ObjectType != 2 || c.ChanConfig < 1 || c.ChanConfig > 2 {
				t.Fatalf("accepted config %+v", c)
			}
		}
	})
}

// FuzzDecodeFrame asserts the ADTS frame decoder converts every malformed
// input into an error instead of panicking or reading out of bounds, and that
// SkipFrame accepts the same units as a full decode and leaves the PNS
// generator in the same state. checkedAppendS16 also compares every tonal band and
// every S16 sample with the reference versions of the fused steps. A second round
// on the same unit exercises the configured and mid-stream paths.
func FuzzDecodeFrame(f *testing.F) {
	f.Add([]byte{0xff, 0xf1, 0x4c, 0x80, 0x0d, 0x3f, 0xfc, 0x01, 0x18, 0x20, 0x07})
	// Mono 48 kHz, eight short windows in groups of 3, 2 and 3, three PNS bands
	// in each group: the generator advances once per window of a group.
	f.Add([]byte{0xff, 0xf1, 0x4c, 0x40, 0x02, 0x3f, 0xfc, 0x01, 0x2c, 0x87, 0xaf, 0x5e, 0xbd, 0x70, 0x00, 0x01, 0xc0})
	// Tonal frames: every window sequence, M/S and intensity stereo, pulses.
	for _, name := range []string{"is_head", "ms_head", "pulse_m48"} {
		data, err := os.ReadFile(filepath.Join("testdata", name+".adts"))
		if err != nil {
			f.Fatal(err)
		}
		for _, frame := range splitADTSFrames(f, data) {
			f.Add(frame)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		full, skip := NewADTS(), NewADTS()
		for range 2 {
			err := checkedAppendS16(t, full, data)
			skipErr := skip.SkipFrame(data)
			if (err == nil) != (skipErr == nil) {
				t.Fatalf("SkipFrame returned %v, AppendS16 %v", skipErr, err)
			}
			if skip.randomState != full.randomState {
				t.Fatalf("PNS state %#x after SkipFrame, %#x after a full decode", skip.randomState, full.randomState)
			}
		}
	})
}
