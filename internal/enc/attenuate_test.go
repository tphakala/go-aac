// SPDX-License-Identifier: LGPL-2.1-or-later

package enc

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"testing"

	"github.com/tphakala/go-aac/internal/quality"
)

// encodeUntilError encodes frames of 1024 samples per channel and returns the
// index and the error of the first frame that fails, or n and nil.
func encodeUntilError(t *testing.T, e *Encoder, n int, sample func(ch, i int) float64) (int, error) {
	t.Helper()
	in := make([][]float32, e.Channels())
	for f := range n {
		for ch := range in {
			in[ch] = make([]float32, frameSize)
			for i := range in[ch] {
				in[ch][i] = float32(sample(ch, f*frameSize+i))
			}
		}
		if _, err := e.EncodeFrame(nil, in); err != nil {
			return f, err
		}
	}
	return n, nil
}

// TestLoudOnsetEncodes starts loud noise at positions all over a frame, twice, so
// that some onsets fall into the part of the short windows which the clipping scan
// of the C does not read. The second onset comes after the switch to whole-spectrum
// attenuation. Twoloop skips the two onsets at which it does not converge at full
// scale either.
func TestLoudOnsetEncodes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		coder    CoderKind
		channels int
	}{{"nmr mono", CoderNMR, 1}, {"nmr stereo", CoderNMR, 2}, {"fast mono", CoderFast, 1}, {"twoloop mono", CoderTwoLoop, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			for onset := 0; onset < frameSize; onset += 64 {
				if tc.coder == CoderTwoLoop && (onset == 704 || onset == 768) {
					continue
				}
				e, err := New(Config{SampleRate: 48000, Channels: tc.channels, Bitrate: 128000, Coder: tc.coder})
				if err != nil {
					t.Fatal(err)
				}
				rng := rand.New(rand.NewSource(1))
				f, err := encodeUntilError(t, e, 12, func(_, i int) float64 {
					v := 0.95 * (2*rng.Float64() - 1)
					if first := i - 3*frameSize - onset; first >= 0 && i < 6*frameSize || i >= 8*frameSize+onset {
						return v * (1 << 28)
					}
					return 0
				})
				if err != nil {
					t.Errorf("onset at %d: frame %d: %v", onset, f, err)
				}
			}
		})
	}
}

// TestOneLoudChannelEncodes requires the attenuation to start from either channel.
func TestOneLoudChannelEncodes(t *testing.T) {
	for _, kind := range []CoderKind{CoderNMR, CoderFast, CoderTwoLoop} {
		for loud := range 2 {
			e, err := New(Config{SampleRate: 48000, Channels: 2, Bitrate: 128000, Coder: kind})
			if err != nil {
				t.Fatal(err)
			}
			rng := rand.New(rand.NewSource(1))
			f, err := encodeUntilError(t, e, 6, func(ch, _ int) float64 {
				v := 0.5 * (2*rng.Float64() - 1)
				if ch == loud {
					v *= 1 << 24
				}
				return v
			})
			if err != nil {
				t.Errorf("coder %d, channel %d loud: frame %d: %v", kind, loud, f, err)
			}
		}
	}
}

// TestRateControlStuckStays encodes a program on which twoloop cannot converge. At
// full scale nothing clips and there is no second run; above it, the second run
// fails as well. Loud frames that follow must not clear the error: the failed frame
// is missing from the stream.
func TestRateControlStuckStays(t *testing.T) {
	chirps, ok := quality.ProgramByName("bird-chirps")
	if !ok {
		t.Fatal("no such program")
	}
	const frames = 16
	x := chirps.Gen(44100, frames*frameSize)[0]
	for _, gain := range []float64{1, 1024} {
		t.Run(fmt.Sprintf("gain %v", gain), func(t *testing.T) {
			e, err := New(Config{SampleRate: 44100, Channels: 1, Bitrate: 128000, Coder: CoderTwoLoop})
			if err != nil {
				t.Fatal(err)
			}
			if f, err := encodeUntilError(t, e, frames, func(_, i int) float64 { return gain * x[i] }); !errors.Is(err, ErrRateControlStuck) {
				t.Fatalf("frame %d: error %v, want ErrRateControlStuck", f, err)
			}
			rng := rand.New(rand.NewSource(1))
			for range 4 {
				if _, err := encodeUntilError(t, e, 1, func(_, _ int) float64 { return 1e6 * rng.Float64() }); !errors.Is(err, ErrRateControlStuck) {
					t.Fatalf("a loud frame after the failed one: error %v, want ErrRateControlStuck", err)
				}
			}
		})
	}
}

// TestInvalidAudioFromLoudSamples pins the level at which finite samples overflow
// the spectrum: a tone at 1<<28 encodes, one at the level of 32-bit integers returns
// ErrInvalidAudio, on a call after the priming one.
func TestInvalidAudioFromLoudSamples(t *testing.T) {
	for _, tc := range []struct {
		peak float64
		want error
	}{{1 << 28, nil}, {1 << 31, ErrInvalidAudio}} {
		e, err := New(Config{SampleRate: 48000, Channels: 1, Bitrate: 128000})
		if err != nil {
			t.Fatal(err)
		}
		f, err := encodeUntilError(t, e, 6, func(_, i int) float64 {
			return tc.peak * math.Sin(2*math.Pi*1000*float64(i)/48000)
		})
		if !errors.Is(err, tc.want) || err != nil && f == 0 {
			t.Errorf("peak %g: frame %d: error %v, want %v", tc.peak, f, err, tc.want)
		}
	}
}
