// SPDX-License-Identifier: LGPL-2.1-or-later

package enc

import (
	"errors"
	"math"
	"math/rand"
	"strings"
	"testing"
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
// attenuation.
func TestLoudOnsetEncodes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		coder    CoderKind
		channels int
	}{{"nmr mono", CoderNMR, 1}, {"nmr stereo", CoderNMR, 2}, {"fast mono", CoderFast, 1}, {"twoloop mono", CoderTwoLoop, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			for onset := 0; onset < frameSize; onset += 64 {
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

// TestRateControlStuckStays provokes the error from inside, since no input is known
// that reaches it: the spectrum of a noise frame is raised far above the peak measured
// on its samples, so nothing is attenuated and neither twoloop nor the fast coder
// converges. Loud frames that follow must not clear the error: the failed frame is
// missing from the stream.
func TestRateControlStuckStays(t *testing.T) {
	e, err := New(Config{SampleRate: 48000, Channels: 1, Bitrate: 128000, Coder: CoderTwoLoop})
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(1))
	if f, err := encodeUntilError(t, e, 4, func(_, _ int) float64 { return 0.95 * (2*rng.Float64() - 1) }); err != nil {
		t.Fatalf("frame %d: %v", f, err)
	}
	sce := &e.cpe.Ch[0]
	for i := range sce.PCoeffs {
		sce.PCoeffs[i] *= 1 << 28
	}
	sce.Coeffs = sce.PCoeffs
	e.encodeFrameOrAttenuate(1)
	if !errors.Is(e.err, ErrRateControlStuck) || !strings.Contains(e.err.Error(), "at 128000 bps, 48000 Hz") {
		t.Fatalf("error %v, want ErrRateControlStuck with the configuration", e.err)
	}
	for range 4 {
		if _, err := encodeUntilError(t, e, 1, func(_, _ int) float64 { return 1e6 * rng.Float64() }); !errors.Is(err, ErrRateControlStuck) {
			t.Fatalf("a loud frame after the failed one: error %v, want ErrRateControlStuck", err)
		}
	}
}

// TestStuckFrameDoesNotAllocate encodes noise that starts after silence where twoloop
// does not converge, in a new stream and in one that an earlier loud frame has switched
// to whole-spectrum attenuation.
func TestStuckFrameDoesNotAllocate(t *testing.T) {
	cfg := Config{SampleRate: 48000, Channels: 1, Bitrate: 128000, Coder: CoderTwoLoop}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	const frames = 6
	in := make([][][]float32, frames)
	rng := rand.New(rand.NewSource(1))
	for f := range in {
		in[f] = [][]float32{make([]float32, frameSize)}
		for i := range in[f][0] {
			if v := 0.95 * (2*rng.Float64() - 1); f*frameSize+i >= 3*frameSize+704 {
				in[f][0][i] = float32(v)
			}
		}
	}
	buf := make([]byte, 0, maxFrameBits/8)
	for _, clipWhole := range []bool{false, true} {
		// AllocsPerRun also counts what the runtime allocates in the background. The
		// average over the runs rounds down to 0 if that is less than one per run.
		allocs := testing.AllocsPerRun(5, func() {
			if err := e.Reset(cfg); err != nil {
				t.Fatal(err)
			}
			e.clipWhole = clipWhole
			for f := range in {
				if _, err := e.EncodeFrame(buf, in[f]); err != nil {
					t.Fatalf("clipWhole %v: frame %d: %v", clipWhole, f, err)
				}
			}
		})
		if allocs != 0 {
			t.Errorf("clipWhole %v: %.0f allocations, want 0", clipWhole, allocs)
		}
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
