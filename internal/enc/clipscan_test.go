// SPDX-License-Identifier: LGPL-2.1-or-later

package enc

import (
	"testing"

	"github.com/tphakala/go-aac/internal/coder"
)

// TestClippingScanCoversWindow pins the range of the clipping scan: a peak on
// the first or last of the 2048 samples behind a long block sets the attenuation,
// one just past them does not. No golden stream is loud enough to show this.
func TestClippingScanCoversWindow(t *testing.T) {
	for _, tc := range []struct {
		pos  int
		clip bool
	}{{0, true}, {2047, true}, {2048, false}} {
		e, err := New(Config{SampleRate: 48000, Channels: 1, Bitrate: 128000})
		if err != nil {
			t.Fatal(err)
		}
		e.planarSamples[0][tc.pos] = -0.99
		if err := e.analyzeWindowAndTransform(0, true); err != nil {
			t.Fatal(err)
		}
		ics := &e.cpe.Ch[0].ICS
		if ics.NumWindows != 1 || ics.WindowClipping[0] != tc.clip || (ics.ClipAvoidanceFactor < 1) != tc.clip {
			t.Errorf("peak at %d: %d windows, clipping %v, factor %v, want clipping %v", tc.pos,
				ics.NumWindows, ics.WindowClipping[0], ics.ClipAvoidanceFactor, tc.clip)
		}
	}
}

// TestClippingScanClears requires a quiet frame after a loud one to drop the
// clipping flag and the attenuation.
func TestClippingScanClears(t *testing.T) {
	e, err := New(Config{SampleRate: 48000, Channels: 1, Bitrate: 128000})
	if err != nil {
		t.Fatal(err)
	}
	ics := &e.cpe.Ch[0].ICS
	for _, peak := range []float32{0.99, 0} {
		clip := peak > clipAvoidanceFactor
		e.planarSamples[0][100] = peak
		if err := e.analyzeWindowAndTransform(0, true); err != nil {
			t.Fatal(err)
		}
		if ics.WindowClipping[0] != clip || (ics.ClipAvoidanceFactor < 1) != clip {
			t.Fatalf("peak %v: clipping %v, factor %v", peak, ics.WindowClipping[0], ics.ClipAvoidanceFactor)
		}
	}
}

// TestClippingScanCoversShortWindows pins the range the scan reads for each of
// the eight short windows: 256 samples from w*128. That is where the C looks
// (aacenc.c:1091-1100 @ d09d5afc3a), although the windows themselves start 448
// samples later.
func TestClippingScanCoversShortWindows(t *testing.T) {
	for _, tc := range []struct {
		pos  int
		clip [8]bool
	}{{0, [8]bool{0: true}}, {128, [8]bool{0: true, 1: true}}, {1151, [8]bool{7: true}}, {1152, [8]bool{}}} {
		e, err := New(Config{SampleRate: 48000, Channels: 1, Bitrate: 128000})
		if err != nil {
			t.Fatal(err)
		}
		ics := &e.cpe.Ch[0].ICS
		ics.WindowSequence[0] = coder.EightShortSequence
		if err := e.analyzeWindowAndTransform(0, true); err != nil { // a long start block, which leads into the short ones
			t.Fatal(err)
		}
		e.planarSamples[0][tc.pos] = -0.99
		if err := e.analyzeWindowAndTransform(0, true); err != nil {
			t.Fatal(err)
		}
		if ics.NumWindows != 8 || ics.WindowClipping != tc.clip {
			t.Errorf("peak at %d: %d windows, clipping %v, want %v", tc.pos, ics.NumWindows, ics.WindowClipping, tc.clip)
		}
	}
}
