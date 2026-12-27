// SPDX-License-Identifier: LGPL-2.1-or-later

package enc

import (
	"bytes"
	"math"
	"math/rand"
	"testing"

	"github.com/tphakala/go-aac/internal/coder"
)

// encodeStereo48 resets e to a stream of the default coder at 48 kHz and encodes
// frames of a stereo signal. With cShare no channel gives its share of the budget
// away, as in the C.
func encodeStereo48(t *testing.T, e *Encoder, bitrate, frames int, cShare bool, sig func(ch, i int) float64) [][]byte {
	t.Helper()
	if err := e.Reset(Config{SampleRate: 48000, Channels: 2, Bitrate: bitrate}); err != nil {
		t.Fatal(err)
	}
	out := make([][]byte, 0, frames)
	for f := range frames {
		in := [][]float32{make([]float32, frameSize), make([]float32, frameSize)}
		for i := range frameSize {
			for ch := range in {
				in[ch][i] = float32(sig(ch, f*frameSize+i))
			}
		}
		if cShare {
			e.nmrShareUntil = [2]int64{math.MaxInt64, math.MaxInt64}
		}
		au, err := e.EncodeFrame(nil, in)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, au)
	}
	return out
}

func kbps48(aus [][]byte) float64 {
	n := 0
	for _, au := range aus {
		n += len(au)
	}
	return float64(n) * 8 * 48 / float64(len(aus)*frameSize)
}

// TestNMRSilentChannelRate requires the target rate next to a digitally silent
// channel, from the start of the stream (issue #156). All streams come from one
// encoder, so a channel that is silent in one was busy in an earlier one. At 200 kbps
// the reservoir of 1024 bits has to be in use, not full. At 320 kbps a frame needs more
// than the 5800 bits a channel is planned with, and only the floor of the reservoir
// window gets it there.
func TestNMRSilentChannelRate(t *testing.T) {
	var e Encoder
	for _, tc := range []struct {
		bitrate  int
		min, max float64 // kbps
	}{
		{200000, 194, 204},
		{320000, 300, 324},
	} {
		for silent := range 2 {
			rng := rand.New(rand.NewSource(1))
			aus := encodeStereo48(t, &e, tc.bitrate, 60, false, func(ch, _ int) float64 {
				if ch == silent {
					return 0
				}
				return 0.2 * rng.NormFloat64()
			})
			if r := kbps48(aus[10:]); r < tc.min || r > tc.max || tc.bitrate == 200000 && e.nmr.RCFill > 800 {
				t.Errorf("%d bps, channel %d silent: %.1f kbps, reservoir at %d bits", tc.bitrate, silent, r, e.nmr.RCFill)
			}
		}
	}
}

// TestNMRIdleCarrierKeepsShare has a left channel that is idle but carries the
// intensity bands of the pair. If it gave its share away, both channels would spend
// it, and the stream stayed 2.5% above its target.
func TestNMRIdleCarrierKeepsShare(t *testing.T) {
	var e Encoder
	aus := encodeStereo48(t, &e, 128000, 120, false, func(ch, i int) float64 {
		v := 0.3 * math.Sin(2*math.Pi*997*float64(i)/48000)
		if ch == 0 {
			v *= 5e-8
		}
		return v
	})
	if r := kbps48(aus[20:]); r > 129 {
		t.Errorf("%.1f kbps, want 128 at most", r)
	}
}

// TestNMRPauseKeepsShare requires the budget of the C through a pause of up to
// nmrIdleHold idle frames, and in a pause of both channels.
func TestNMRPauseKeepsShare(t *testing.T) {
	const before = 5
	for _, tc := range []struct {
		name   string
		paused [2]bool
		frames int // of silent input; the first of them still holds the end of the noise
		same   bool
	}{
		{"left, hold", [2]bool{true, false}, nmrIdleHold + 1, true},
		{"left, longer", [2]bool{true, false}, nmrIdleHold + 2, false},
		{"both, longer", [2]bool{true, true}, nmrIdleHold + 10, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var aus [2][][]byte
			for i := range aus {
				var e Encoder
				rng := rand.New(rand.NewSource(1))
				aus[i] = encodeStereo48(t, &e, 128000, before+tc.frames+4, i == 1, func(ch, i int) float64 {
					v := 0.2 * rng.NormFloat64()
					if f := i/frameSize - before; tc.paused[ch] && f >= 0 && f < tc.frames {
						return 0
					}
					return v
				})
			}
			if same := bytes.Equal(bytes.Join(aus[0], nil), bytes.Join(aus[1], nil)); same != tc.same {
				t.Errorf("same bytes as with the budget of the C: %v, want %v", same, tc.same)
			}
		})
	}
}

// TestNMRIdleChannelsRerun requires one answer for all passes of a frame, and that a
// pass that finds the channel busy counts for the frame.
func TestNMRIdleChannelsRerun(t *testing.T) {
	e, err := New(Config{SampleRate: 48000, Channels: 2, Bitrate: 128000})
	if err != nil {
		t.Fatal(err)
	}
	for ch := range 2 {
		ics := &e.cpe.Ch[ch].ICS
		ics.NumWindows, ics.NumSwb, ics.SwbSizes = 1, 1, []uint8{4}
	}
	for i, s := range []struct {
		frame      int64
		busy, want bool // channel 1; channel 0 is always busy
	}{
		{1, true, false},
		{1 + nmrIdleHold, false, false},
		{1 + nmrIdleHold, false, false}, // a second pass is not a second idle frame
		{2 + nmrIdleHold, false, true},
		{2 + nmrIdleHold, true, false},
		{2 + nmrIdleHold, false, false},
	} {
		e.frameNum = s.frame
		for ch, busy := range [2]bool{true, s.busy} {
			e.psy.Ch[ch].PsyBands[0] = coder.PsyBand{Energy: float32(2 * b2i(busy)), Threshold: 1}
		}
		if got := e.nmrIdleChannels(); got != [2]bool{false, s.want} {
			t.Errorf("step %d, frame %d: %v, want %v for channel 1", i, s.frame, got, s.want)
		}
	}
}
