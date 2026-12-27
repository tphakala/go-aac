// SPDX-License-Identifier: LGPL-2.1-or-later
package aac

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/cmplx"
	"math/rand"
	"slices"
	"testing"

	"github.com/tphakala/go-aac/internal/quality"
)

func synthFrame(n int, phase float64) []float32 {
	out := make([]float32, n)
	for i := range n {
		out[i] = float32(0.4 * math.Sin(2*math.Pi*440*(float64(i)+phase)/48000))
	}
	return out
}

// encodeConcat feeds twenty generated mono frames through e, drains it and
// returns the concatenated access units. It is the byte-identity vehicle for
// the tests that compare two encoders: the input is a deterministic function of
// sample index, so two encoders fed by it see identical input.
//
// The twenty phase-shifted frames are exactly sample indices 0..20479 of one
// continuous synthFrame(20*FrameSize, 0) render (frame i carries phase
// i*FrameSize, so its sample j maps to global index i*FrameSize+j), so this
// routes through encodeDrain (encoder_delay_test.go), the shared feed-and-drain
// loop the collection helpers reuse.
func encodeConcat(t *testing.T, e *Encoder) []byte {
	t.Helper()
	return bytes.Join(encodeDrain(t, e, [][]float32{synthFrame(20*FrameSize, 0)}), nil)
}

func TestEncoderConfigValidate(t *testing.T) {
	if _, err := NewEncoder(EncoderConfig{SampleRate: 48000, Channels: 1}); err != nil {
		t.Fatalf("minimal valid config rejected: %v", err)
	}
	bad := []EncoderConfig{
		{SampleRate: 22050, Channels: 1},
		{SampleRate: 48000, Channels: 0},
		{SampleRate: 48000, Channels: 3},
		{SampleRate: 48000, Channels: 1, Bitrate: -1},
		{SampleRate: 48000, Channels: 1, Cutoff: 24001},
		{SampleRate: 48000, Channels: 1, Coder: 99},
	}
	for _, cfg := range bad {
		if _, err := NewEncoder(cfg); err == nil {
			t.Errorf("config %+v accepted, want error", cfg)
		}
	}
}

// TestEncodeFramePrimingAndDrain pins the frame-level contract: the first
// call emits nothing (priming), every later call emits one access unit,
// and the drain loop emits the queued remainder then stops.
func TestEncodeFramePrimingAndDrain(t *testing.T) {
	e, err := NewEncoder(EncoderConfig{SampleRate: 48000, Channels: 1, Bitrate: 96000})
	if err != nil {
		t.Fatal(err)
	}
	frame := synthFrame(FrameSize, 0)
	dst, err := e.EncodeFrame(nil, [][]float32{frame})
	if err != nil {
		t.Fatal(err)
	}
	if len(dst) != 0 {
		t.Fatalf("priming call emitted %d bytes, want 0", len(dst))
	}
	dst, err = e.EncodeFrame(dst, [][]float32{frame})
	if err != nil {
		t.Fatal(err)
	}
	if len(dst) == 0 {
		t.Fatal("second call emitted nothing")
	}
	drains := 0
	for !e.Drained() {
		var out []byte
		out, err = e.EncodeFrame(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(out) > 0 {
			drains++
		}
	}
	if drains == 0 {
		t.Fatal("drain emitted no access units")
	}
	// Drained: further nil calls append nothing.
	out, err := e.EncodeFrame(nil, nil)
	if err != nil || len(out) != 0 {
		t.Fatalf("post-drain call: %d bytes, err %v", len(out), err)
	}
}

func TestEncodeFrameInvalidAudio(t *testing.T) {
	e, err := NewEncoder(EncoderConfig{SampleRate: 48000, Channels: 1})
	if err != nil {
		t.Fatal(err)
	}
	frame := synthFrame(FrameSize, 0)
	if _, err := e.EncodeFrame(nil, [][]float32{frame}); err != nil { // priming
		t.Fatal(err)
	}
	// Samples are checked at ingest, so the NaN is rejected on the same
	// call that carries it.
	frame[100] = float32(math.NaN())
	_, got := e.EncodeFrame(nil, [][]float32{frame})
	if !errors.Is(got, ErrInvalidAudio) {
		t.Fatalf("NaN input: %v, want ErrInvalidAudio", got)
	}
}

func TestEncodeFrameArgumentErrors(t *testing.T) {
	e, err := NewEncoder(EncoderConfig{SampleRate: 48000, Channels: 2})
	if err != nil {
		t.Fatal(err)
	}
	mono := [][]float32{synthFrame(FrameSize, 0)}
	if _, err := e.EncodeFrame(nil, mono); err == nil {
		t.Error("wrong channel count accepted")
	}
	tooLong := [][]float32{make([]float32, FrameSize+1), make([]float32, FrameSize+1)}
	if _, err := e.EncodeFrame(nil, tooLong); err == nil {
		t.Error("oversized frame accepted")
	}
	ragged := [][]float32{make([]float32, FrameSize), make([]float32, FrameSize-1)}
	if _, err := e.EncodeFrame(nil, ragged); err == nil {
		t.Error("ragged channel slices accepted")
	}
}

// TestAppendADTSHeaderPublic checks the exported framing helper against
// the package's own unexported writer (already golden-tested against
// FFmpeg's muxer bytes) and its argument validation.
func TestAppendADTSHeaderPublic(t *testing.T) {
	got, err := AppendADTSHeader(nil, 48000, 1, 300)
	if err != nil {
		t.Fatal(err)
	}
	want := appendADTSHeader(nil, 3, 1, 300)
	if !bytes.Equal(got, want) {
		t.Fatalf("public header % x, internal % x", got, want)
	}
	if _, err := AppendADTSHeader(nil, 22222, 1, 300); err == nil {
		t.Error("bad sample rate accepted")
	}
	if _, err := AppendADTSHeader(nil, 48000, 0, 300); err == nil {
		t.Error("channel config 0 accepted")
	}
	if _, err := AppendADTSHeader(nil, 48000, 1, maxADTSPayload+1); err == nil {
		t.Error("oversized payload accepted")
	}
}

// TestEncoderResetByteIdentity: the low-level Reset must be
// indistinguishable from a fresh NewEncoder.
func TestEncoderResetByteIdentity(t *testing.T) {
	cfg := EncoderConfig{SampleRate: 44100, Channels: 1, Bitrate: 128000, Coder: CoderTwoLoop}
	fresh, err := NewEncoder(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := encodeConcat(t, fresh)

	reused, err := NewEncoder(EncoderConfig{SampleRate: 48000, Channels: 2, Bitrate: 96000})
	if err != nil {
		t.Fatal(err)
	}
	// Dirty it with a different shape (stereo frames for the stereo config).
	stereo := [][]float32{synthFrame(FrameSize, 3), synthFrame(FrameSize, 7)}
	var scratch []byte
	for range 10 {
		if scratch, err = reused.EncodeFrame(scratch, stereo); err != nil {
			t.Fatal(err)
		}
	}
	for !reused.Drained() {
		if scratch, err = reused.EncodeFrame(scratch, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := reused.Reset(cfg); err != nil {
		t.Fatal(err)
	}
	if got := encodeConcat(t, reused); !bytes.Equal(got, want) {
		t.Fatalf("Reset encoder differs from fresh (%d vs %d bytes)", len(got), len(want))
	}
}

// TestDefaultBitrateIsTheZeroValueTarget pins the exported constant to the
// behaviour it documents: leaving Bitrate zero must encode exactly as though
// the caller had passed DefaultBitrate. A caller that pre-sizes a buffer from
// DefaultBitrate depends on this, so drift between the two has to break here.
func TestDefaultBitrateIsTheZeroValueTarget(t *testing.T) {
	encode := func(bitrate int) []byte {
		t.Helper()
		e, err := NewEncoder(EncoderConfig{SampleRate: 48000, Channels: 1, Bitrate: bitrate})
		if err != nil {
			t.Fatal(err)
		}
		return encodeConcat(t, e)
	}
	implicit, explicit := encode(0), encode(DefaultBitrate)
	if !bytes.Equal(implicit, explicit) {
		t.Fatalf("Bitrate 0 and Bitrate DefaultBitrate (%d) differ: %d vs %d bytes",
			DefaultBitrate, len(implicit), len(explicit))
	}
}

// TestEncodeFrameSteadyStateAllocs is the low-level allocation gate: with
// capacity in dst, EncodeFrame allocates nothing, for all three coders.
func TestEncodeFrameSteadyStateAllocs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		coder Coder
		ch    int
	}{
		{"nmr_mono", CoderNMR, 1},
		{"nmr_stereo", CoderNMR, 2},
		{"twoloop_stereo", CoderTwoLoop, 2},
		{"fast_mono", CoderFast, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, err := NewEncoder(EncoderConfig{SampleRate: 48000, Channels: tc.ch, Bitrate: 128000, Coder: tc.coder})
			if err != nil {
				t.Fatal(err)
			}
			frames := make([][]float32, tc.ch)
			for c := range frames {
				frames[c] = synthFrame(FrameSize, float64(c)*17)
			}
			dst := make([]byte, 0, 4096)
			for range 8 {
				if dst, err = e.EncodeFrame(dst[:0], frames); err != nil {
					t.Fatal(err)
				}
			}
			allocs := testing.AllocsPerRun(50, func() {
				if dst, err = e.EncodeFrame(dst[:0], frames); err != nil {
					t.Fatal(err)
				}
			})
			t.Logf("%s: %.2f allocs/frame", tc.name, allocs)
			if allocs > 0 {
				t.Errorf("EncodeFrame allocates %.2f/op, want 0", allocs)
			}
		})
	}
}

// TestEncodeFrameRejectsAudioAfterShortFrame enforces the documented rule that
// only the final frame of a stream may be shorter than FrameSize. A short frame
// followed by more audio would otherwise inject zero-padding mid-stream.
func TestEncodeFrameRejectsAudioAfterShortFrame(t *testing.T) {
	e, err := NewEncoder(EncoderConfig{SampleRate: 48000, Channels: 1, Bitrate: 96000})
	if err != nil {
		t.Fatal(err)
	}
	full := synthFrame(FrameSize, 0)
	short := synthFrame(FrameSize/2, 1)
	var dst []byte
	if dst, err = e.EncodeFrame(dst, [][]float32{full}); err != nil { // priming
		t.Fatal(err)
	}
	if dst, err = e.EncodeFrame(dst, [][]float32{short}); err != nil { // short is allowed once
		t.Fatalf("short frame rejected: %v", err)
	}
	if _, err = e.EncodeFrame(dst, [][]float32{full}); err == nil {
		t.Fatal("expected an error submitting audio after a short frame")
	}
	if _, err = e.EncodeFrame(dst, nil); err != nil { // nil flush is still allowed
		t.Fatalf("flush after short frame rejected: %v", err)
	}
}

// TestZeroValueEncoderPanicFree covers the "no panics escape the API" contract
// for a zero-value Encoder (enc is nil): the methods must error or return safe
// zero values rather than dereference nil.
func TestZeroValueEncoderPanicFree(t *testing.T) {
	var e Encoder
	if _, err := e.EncodeFrame(nil, [][]float32{synthFrame(FrameSize, 0)}); !errors.Is(err, ErrEncoderClosed) {
		t.Fatalf("zero-value EncodeFrame err = %v, want ErrEncoderClosed", err)
	}
	if !e.Drained() {
		t.Fatal("zero-value Drained = false, want true")
	}
	if asc := e.AudioSpecificConfig(); asc != nil {
		t.Fatalf("zero-value AudioSpecificConfig = % x, want nil", asc)
	}
	_ = e.Stats() // must not panic on a zero-value encoder
}

// TestEncodeNearSilentChannel encodes stereo with white noise on one channel and
// next to nothing on the other. Intensity stereo cannot carry such a pair: the
// noise channel lost its treble at 128 kbps, and above the intensity rate mid/side
// put that treble into the quiet channel instead (issue #145). The level ratio
// also used to index the dequantizer tables out of range and panic.
func TestEncodeNearSilentChannel(t *testing.T) {
	const frames = 24
	for _, tc := range []struct {
		name  string
		quiet int // index of the nearly silent channel
		fill  func(i int, noise float64) float64
	}{
		{"idle left", 0, func(i int, _ float64) float64 {
			if i%FrameSize == 0 {
				return 1.0 / (1 << 23) // one LSB of 24-bit PCM, as an unconnected input gives
			}
			return 0
		}},
		{"faded right", 1, func(_ int, noise float64) float64 {
			return 1e-22 * noise // the tail of a filter or a fade in float32
		}},
	} {
		for _, bitrate := range []int{128000, 200000} {
			t.Run(fmt.Sprintf("%s %d", tc.name, bitrate), func(t *testing.T) {
				rng := rand.New(rand.NewSource(1))
				sig := [][]float32{make([]float32, frames*FrameSize), make([]float32, frames*FrameSize)}
				for i := range sig[0] {
					sig[1-tc.quiet][i] = float32(0.2 * rng.NormFloat64())
					sig[tc.quiet][i] = float32(tc.fill(i, rng.NormFloat64()))
				}
				aus, asc := encodeCollect(t, EncoderConfig{SampleRate: 48000, Channels: 2, Bitrate: bitrate}, sig)
				_, pcmS16, _ := decodeAll(t, asc, aus)
				src, dec := make([]float64, frames*FrameSize), make([]float64, frames*FrameSize)
				for i := range src {
					src[i] = 32768 * float64(sig[1-tc.quiet][i])
				}
				out := s16leToFloat(pcmS16)
				for i := range len(out) / 2 {
					if v := out[2*i+tc.quiet]; v < -1 || v > 1 {
						t.Fatalf("the nearly silent channel decodes to %v at sample %d", v, i)
					}
					if n := i - EncoderDelay; n >= 0 && n < len(dec) {
						dec[n] = out[2*i+1-tc.quiet]
					}
				}
				// The first intensity band on its own, then the rest of the treble.
				for _, b := range [][2]int{{6300, 6800}, {8000, 14000}} {
					if d := bandDB(dec, b[0], b[1]) - bandDB(src, b[0], b[1]); math.Abs(d) > 2 {
						t.Errorf("%d to %d Hz decodes at %.1f dB of its level", b[0], b[1], d)
					}
				}
			})
		}
	}
}

// TestEncodeQuietChannelKeepsTreble encodes the same tones on both channels, one of
// them 40 dB down. Above the intensity rate mid/side put noise into the treble of the
// quiet channel that was louder than the tones there (issue #152).
func TestEncodeQuietChannelKeepsTreble(t *testing.T) {
	const frames, tones = 24, 60
	rng := rand.New(rand.NewSource(1))
	loud := make([]float64, frames*FrameSize)
	for range tones {
		freq, phase := 200+17300*rng.Float64(), 2*math.Pi*rng.Float64()
		for i := range loud {
			loud[i] += 0.018 * math.Sin(2*math.Pi*freq*float64(i)/48000+phase) // -20 dBFS in all
		}
	}
	for quiet := range 2 {
		t.Run(fmt.Sprintf("channel %d", quiet), func(t *testing.T) {
			sig := [][]float32{make([]float32, len(loud)), make([]float32, len(loud))}
			src := make([]float64, len(loud))
			for i, v := range loud {
				sig[1-quiet][i] = float32(v)
				sig[quiet][i] = float32(0.01 * v)
				src[i] = 32768 * 0.01 * v
			}
			aus, asc := encodeCollect(t, EncoderConfig{SampleRate: 48000, Channels: 2, Bitrate: 200000}, sig)
			_, pcmS16, _ := decodeAll(t, asc, aus)
			out := s16leToFloat(pcmS16)[2*EncoderDelay:]
			noise := make([]float64, len(src))
			for i := range noise {
				noise[i] = out[2*i+quiet] - src[i]
			}
			d := bandDB(noise, 6500, 16000) - bandDB(src, 6500, 16000)
			if d > -15 {
				t.Errorf("the noise in the quiet channel is at %.1f dB of its tones, want -15 dB or less", d)
			}
		})
	}
}

// bandDB returns the level of x, sampled at 48 kHz, between two frequencies. It
// leaves out the first frames, where the start of the noise is coded in short
// windows and without intensity stereo.
func bandDB(x []float64, from, to int) float64 {
	const n = 512
	var window [n]float64
	var twiddle [n]complex128
	for i := range n {
		window[i] = 1 - math.Cos(2*math.Pi*float64(i)/n)
		twiddle[i] = cmplx.Rect(1, -2*math.Pi*float64(i)/n)
	}
	var sum float64
	for o := 8 * n; o+n <= len(x); o += 4 * n {
		for k := from * n / 48000; k <= to*n/48000; k++ {
			var c complex128
			for i, v := range x[o : o+n] {
				c += complex(v*window[i], 0) * twiddle[k*i%n]
			}
			sum += real(c)*real(c) + imag(c)*imag(c)
		}
	}
	return 10 * math.Log10(sum)
}

// TestEncodeFarAboveFullScale encodes white noise at the level of 32-bit integers
// converted without scaling, which used to end in "rate control cannot converge" at
// the first coded frame. The encoder scales such frames down to full scale, so the
// stream must decode to the level of the same noise at full scale, at the same rate.
func TestEncodeFarAboveFullScale(t *testing.T) {
	const frames, fullScale = 20, 0.95
	for _, tc := range testCoders {
		for ch := 1; ch <= 2; ch++ {
			t.Run(tc.name+"_"+chLabelFor(ch), func(t *testing.T) {
				rng := rand.New(rand.NewSource(1))
				ref, loud := make([][]float32, ch), make([][]float32, ch)
				for c := range ref {
					ref[c] = make([]float32, frames*FrameSize)
					loud[c] = make([]float32, frames*FrameSize)
					for i := range ref[c] {
						ref[c][i] = float32(fullScale * (2*rng.Float64() - 1))
						loud[c][i] = ref[c][i] * (1 << 31)
					}
				}
				cfg := EncoderConfig{SampleRate: 48000, Channels: ch, Bitrate: 128000, Coder: tc.coder}
				encode := func(sig [][]float32) (rms []float64, size int) {
					aus, asc := encodeCollect(t, cfg, sig)
					for _, au := range aus {
						size += len(au)
					}
					_, pcmS16, _ := decodeAll(t, asc, aus)
					for f := range slices.Chunk(s16leToFloat(pcmS16), ch*FrameSize) {
						var sum float64
						for _, v := range f {
							sum += v * v
						}
						rms = append(rms, math.Sqrt(sum/float64(len(f))))
					}
					return rms, size
				}
				wantRMS, wantSize := encode(ref)
				gotRMS, gotSize := encode(loud)
				if r := float64(gotSize) / float64(wantSize); r < 0.9 || r > 1.1 {
					t.Errorf("%d bytes, %d at full scale", gotSize, wantSize)
				}
				for f := 1; f < len(wantRMS); f++ {
					if d := 20 * math.Log10(gotRMS[f]/wantRMS[f]); !(math.Abs(d) < 1) {
						t.Errorf("frame %d decodes %.1f dB from the level at full scale", f, d)
					}
				}
			})
		}
	}
}

// TestEncodeFarAboveFullScaleEdges stops a loud tone and starts it again at positions
// all over a frame. Two overlapping frames that hold different parts of the tone must
// be scaled down alike, or their time aliases do not cancel and the silence next to
// the tone decodes as a burst. The NMR coder scales every frame down here; the others
// converge on some of these streams, which then are those of the C, bursts included.
func TestEncodeFarAboveFullScaleEdges(t *testing.T) {
	const frames, edge = 12, 256
	level := func(x []float64) float64 {
		sum := edge * 100.0 * 100.0 // -50 dBFS, below it a difference does not matter
		for _, v := range x {
			sum += v * v
		}
		return 10 * math.Log10(sum)
	}
	for pos := 0; pos < FrameSize; pos += 32 {
		stop, start := 4*FrameSize+pos, 8*FrameSize+pos
		decode := func(gain float64) []float64 {
			sig := make([]float32, frames*FrameSize)
			for i := range sig {
				if i < stop || i >= start {
					sig[i] = float32(gain * math.Sin(2*math.Pi*1000/48000*float64(i)))
				}
			}
			aus, asc := encodeCollect(t, EncoderConfig{SampleRate: 48000, Channels: 1, Bitrate: 128000}, [][]float32{sig})
			_, pcmS16, _ := decodeAll(t, asc, aus)
			return s16leToFloat(pcmS16)[EncoderDelay:]
		}
		ref, loud := decode(0.95), decode(0.95*(1<<24))
		if d := level(loud[stop:stop+edge]) - level(ref[stop:stop+edge]); d > 10 {
			t.Errorf("stop at %d: the silence after it is %.1f dB louder than at full scale", pos, d)
		}
		if d := level(loud[start-edge:start]) - level(ref[start-edge:start]); d > 10 {
			t.Errorf("start at %d: the silence before it is %.1f dB louder than at full scale", pos, d)
		}
	}
}

// TestTwoLoopStuckFrame starts a sound after silence at positions where the twoloop
// search cannot bring the frame below the buffer ceiling, whatever lambda is, which
// used to end in "rate control cannot converge". The encoder codes that frame with
// the fast coder. ffmpeg never returns on these inputs, so the reference is the input
// itself: the SNR falls below the limits if the rescued frame starts from the lambda
// at which the twoloop passes ended.
func TestTwoLoopStuckFrame(t *testing.T) {
	const (
		frames  = 16
		clickAt = 3*FrameSize + 736
		noiseAt = 3*FrameSize + 704
	)
	chirps, ok := quality.ProgramByName("bird-chirps")
	if !ok {
		t.Fatal("no such program")
	}
	click, noise := make([]float64, frames*FrameSize), make([]float64, frames*FrameSize)
	rng := rand.New(rand.NewSource(1))
	for i := range noise {
		if v := 0.95 * (2*rng.Float64() - 1); i >= noiseAt {
			noise[i] = v
		}
		if i > clickAt {
			click[i] = 0.3 * math.Sin(2*math.Pi*1000/48000*float64(i))
		}
	}
	click[clickAt] = 0.95
	for _, tc := range []struct {
		name       string
		sampleRate int
		sig        []float64
		onset      int
		minSNR     float64
		// sha256 of the access units, which also differs if the frames after the
		// rescued one are not coded with twoloop. Only for the noise: math.Sin gives
		// the other signals different samples on arm64.
		sha256 string
	}{
		{"chirps", 44100, chirps.Gen(44100, frames*FrameSize)[0], 44100 / 4, 40, ""},
		{"click and tone", 48000, click, clickAt, 40, ""},
		{"noise", 48000, noise, noiseAt, 6, "f54bf7610e14aecd9949c336bd84cbeefd0cb59de8bd3d13ea6467f5f0f4e325"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in, ref := make([]float32, len(tc.sig)), make([]float64, len(tc.sig))
			for i, v := range tc.sig {
				in[i], ref[i] = float32(v), 32768*v
			}
			cfg := EncoderConfig{SampleRate: tc.sampleRate, Channels: 1, Bitrate: 128000, Coder: CoderTwoLoop}
			aus, asc := encodeCollect(t, cfg, [][]float32{in})
			_, pcmS16, _ := decodeAll(t, asc, aus)
			dec := s16leToFloat(pcmS16)[EncoderDelay:]
			from, to := tc.onset, tc.onset+2*FrameSize
			if snr := quality.SNR(ref[from:to], dec[from:to]); !(snr >= tc.minSNR) {
				t.Errorf("SNR after the onset is %.1f dB, want at least %.0f dB", snr, tc.minSNR)
			}
			sum := sha256.Sum256(bytes.Join(aus, nil))
			if got := hex.EncodeToString(sum[:]); tc.sha256 != "" && got != tc.sha256 {
				t.Errorf("sha256 of the access units is %s, want %s", got, tc.sha256)
			}
		})
	}
}
