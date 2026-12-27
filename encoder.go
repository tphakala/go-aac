// SPDX-License-Identifier: LGPL-2.1-or-later

package aac

import (
	"errors"
	"fmt"

	"github.com/tphakala/go-aac/internal/enc"
)

// FrameSize is the number of samples per channel consumed by one
// Encoder.EncodeFrame call and covered by one AAC access unit.
const FrameSize = 1024

// EncoderDelay is the encoder priming delay: the number of leading samples,
// per channel and at the output sample rate, that the decoded output carries
// ahead of the first input sample. A muxer must trim exactly this many leading
// samples from the decoded audio to reproduce the source gaplessly. For an MP4
// edit list whose media timescale is the sample rate (the usual audio
// convention) set the entry's media_time to EncoderDelay; with a different
// timescale scale it accordingly, since media_time is in timescale units while
// EncoderDelay is in samples. For an iTunSMPB tag the priming (encoder delay)
// field is EncoderDelay, always in samples.
//
// The delay is structurally one full frame, because the encoder buffers the
// first frame before emitting any access unit (see EncodeFrame). It is a
// property of go-aac's AAC-LC encoding path, not of AudioSpecificConfig, and it
// describes only the samples this encoder prepends; it makes no claim about any
// additional latency a particular decoder may add to its own output.
const EncoderDelay = FrameSize

// DefaultBitrate is the ABR target selected when a config leaves Bitrate zero:
// 200 kb/s for the whole stream, regardless of channel count. Mirrors
// AV_CODEC_DEFAULT_BITRATE, the bit_rate FFmpeg's encoder receives when the
// caller sets none (libavcodec/options_table.h:47 @ d09d5afc3a).
//
// It is exported so a caller that has to predict the encoded size, such as a
// muxer pre-sizing a buffer, can read the value that will actually be used
// instead of restating it and hoping it does not drift.
const DefaultBitrate = 200_000

// Coder selects the quantizer search strategy. The zero value is CoderNMR,
// upstream's default at the pinned commit. Mirrors enum AACCoder
// (libavcodec/aacenc.h @ d09d5afc3a).
//
// The constants are not ordered by speed. Where the SIMD kernels run, CoderNMR
// is faster than CoderTwoLoop, and CoderFast is the fastest on broadband
// material but several times slower than CoderNMR on tonal material. See each
// constant for the measurements.
//
// The coders also code to different bandwidths when Cutoff is 0, and neither
// is consistently the wider one. CoderNMR takes FFmpeg's tuned
// rate-to-bandwidth table above 32 kb/s per channel, while CoderTwoLoop and
// CoderFast derive the cutoff from the bitrate alone
// (aacenc.c:1592-1614 @ d09d5afc3a). At 48 kHz mono, with the tool defaults,
// that yields, in Hz:
//
//	per channel      32k     64k    128k    192k
//	CoderNMR       14000   16000   18666   20000
//	TwoLoop/Fast   11750   16600   21200   22000
//
// Below 32 kb/s per channel the NMR table does not apply yet, so every coder
// takes the same formula and agrees exactly. From there the NMR table is the
// wider one; the two meet at 14500 Hz at 40 kb/s per channel, and above that
// TwoLoop and Fast are wider. The gap is visible on a spectrogram as a
// different shelf. Set Cutoff explicitly if the coding bandwidth has to stay
// stable across coders.
//
// The tool switches move the bandwidth too, outside the NMR table: the rate
// feeding the cutoff is widened by 15% unless BOTH DisablePNS and DisableIS
// are set (aacenc.c:1609-1610), so disabling the pair narrows the coded
// bandwidth. The NMR table above 32 kb/s per channel is unaffected.
type Coder int

// Quantizer search strategies.
const (
	// CoderNMR is the noise-to-mask-ratio scalefactor trellis, and the
	// default here because it is the default upstream: aac_coder is
	// {.i64 = AAC_CODER_NMR} at aacenc.c:1651 @ d09d5afc3a. Upstream also
	// intends it to be the only coder, as the commit that made it the
	// default (0efac66e7e) states the old coders will soon be removed.
	//
	// FFmpeg's released documentation describes an older coder set in which
	// twoloop is the default and anmr is an experimental, lower quality
	// coder. That text is stale relative to the code at the pin (doc/
	// encoders.texi does not mention the nmr option at all), and anmr is a
	// different coder from the nmr trellis ported here.
	CoderNMR Coder = iota
	// CoderTwoLoop is the ISO 13818-7 Appendix C two-loop search. Where the
	// SIMD kernels run it is slower than CoderNMR, most of all on tonal
	// material, where the rate and distortion loops fight each other and
	// the search runs its full iteration budget every frame. Encoding 20 s
	// of 48 kHz mono at the default bitrate on a Raspberry Pi 5 took 408 ms
	// against CoderNMR's 198 ms on broadband noise, and 2430 ms against
	// 205 ms on a 1400 Hz tone.
	//
	// A frame that the search cannot bring below the frame size limit, on
	// which FFmpeg never returns, is coded with CoderFast, and the next one
	// with this search again.
	CoderTwoLoop
	// CoderFast is the constrained two-loop heuristic, which skips the
	// more expensive adjustments. In the measurements above it was the
	// fastest of the three on broadband noise (122 ms) and slower than
	// CoderNMR on the tone (711 ms).
	CoderFast
)

// kind maps the public enum to the internal one. The two are kept separate
// so the internal ordering can never leak into the public API contract.
func (c Coder) kind() (enc.CoderKind, bool) {
	switch c {
	case CoderNMR:
		return enc.CoderNMR, true
	case CoderTwoLoop:
		return enc.CoderTwoLoop, true
	case CoderFast:
		return enc.CoderFast, true
	default:
		return 0, false
	}
}

// EncoderConfig configures a low-level Encoder. It is a flat struct,
// mirroring opus.EncoderConfig in go-opus: every field's zero value is
// documented, so a literal with only SampleRate and Channels set is a
// complete, valid configuration.
type EncoderConfig struct {
	// SampleRate is the input sample rate in Hz: 44100 or 48000 in v1.
	// Required; there is no zero default.
	SampleRate int
	// Channels is 1 (mono SCE) or 2 (stereo CPE). Required; there is no
	// zero default.
	Channels int

	// Bitrate is the ABR target in bits per second for the whole stream
	// (all channels), e.g. 128000. Zero selects DefaultBitrate. Targets above the AAC buffer model ceiling (6144
	// bits per channel per 1024-sample frame) are clamped, exactly as the
	// C encoder clamps them; negative targets are rejected.
	Bitrate int

	// Cutoff, when > 0, overrides the automatic coding bandwidth in Hz
	// (FFmpeg -cutoff equivalent). It must not exceed SampleRate/2. Leave
	// it 0 for the tuned rate-dependent default.
	Cutoff int

	// Coder selects the quantizer search. The zero value is CoderNMR,
	// upstream's default at the pin and the recommended choice. See Coder
	// for how the alternatives differ in speed and coding bandwidth; note
	// that speed is content dependent rather than a fixed ordering.
	Coder Coder

	// Tool switches are negative (Disable*) so the zero value enables
	// every tool, matching FFmpeg's defaults: TNS, PNS, M/S and I/S on.
	// All four reach every coder.
	//
	// Where a coder reads them differs. CoderTwoLoop and CoderFast decide
	// mid/side and intensity after quantization, so DisableMS and DisableIS
	// skip those searches. CoderNMR decides both before quantization from
	// the psychoacoustic model alone, so there the switches feed that
	// decision instead; with both set it is skipped entirely, as upstream
	// does. The observable contract is the same either way: the tool does
	// not appear in the output.
	//
	// Note DisableIS also feeds the coding-bandwidth formula, independent of
	// the stereo decision: the 15% widening is dropped when both DisablePNS
	// and DisableIS are set, so the pair can narrow the coded bandwidth (I/S
	// is an option flag read independently of channel count). It changes the
	// result only where the cutoff formula applies, as described on Coder, and
	// only where the result is not already clamped. At DefaultBitrate that
	// means stereo CoderTwoLoop and CoderFast narrow, 19187 to 18250 Hz, while
	// mono stays at the 22000 Hz cap either way; CoderNMR is unaffected at
	// either channel count, because at that rate it takes its own rate table
	// instead of the formula.
	DisableTNS bool // disable temporal noise shaping
	DisablePNS bool // disable perceptual noise substitution
	DisableMS  bool // disable the mid/side stereo search
	DisableIS  bool // disable intensity stereo
}

// validate reports the first config problem, or nil.
func (c EncoderConfig) validate() error {
	switch c.SampleRate {
	case 44100, 48000:
	default:
		return fmt.Errorf("go-aac: unsupported sample rate %d (supported: 44100, 48000)", c.SampleRate)
	}
	if c.Channels < 1 || c.Channels > 2 {
		return fmt.Errorf("go-aac: unsupported channel count %d (supported: 1, 2)", c.Channels)
	}
	if c.Bitrate < 0 {
		return fmt.Errorf("go-aac: negative bitrate %d", c.Bitrate)
	}
	if c.Cutoff < 0 || c.Cutoff > c.SampleRate/2 {
		return fmt.Errorf("go-aac: cutoff %d Hz outside 0..%d (half the sample rate)", c.Cutoff, c.SampleRate/2)
	}
	if _, ok := c.Coder.kind(); !ok {
		return fmt.Errorf("go-aac: unknown coder %d", c.Coder)
	}
	return nil
}

// internal converts a validated config to the internal encoder config.
func (c EncoderConfig) internal() enc.Config {
	kind, _ := c.Coder.kind()
	bitrate := c.Bitrate
	if bitrate == 0 {
		bitrate = DefaultBitrate
	}
	return enc.Config{
		SampleRate: c.SampleRate,
		Bitrate:    bitrate,
		Channels:   c.Channels,
		Cutoff:     c.Cutoff,
		Coder:      kind,
		DisableTNS: c.DisableTNS,
		DisablePNS: c.DisablePNS,
		DisableMS:  c.DisableMS,
		DisableIS:  c.DisableIS,
	}
}

// Encoder is the low-level AAC-LC encoder: planar float32 frames in, raw
// access units out, one frame per call. The output is NOT self-framing;
// see EncodeFrame. For interleaved integer PCM in and a streamable ADTS
// stream out, use the pcm package instead.
//
// An Encoder is stateful (MDCT overlap, psychoacoustic history, bit
// reservoir all carry across frames) and is not safe for concurrent use;
// use one Encoder per goroutine.
type Encoder struct {
	enc        *enc.Encoder
	cfg        EncoderConfig
	srIndex    int
	channels   int
	shortFrame bool // a sub-FrameSize frame was submitted; only the final frame may be short
}

// NewEncoder returns an Encoder for cfg. Mirrors aacenc.c:aac_encode_init
// @ d09d5afc3a: bitrate clamping, coding bandwidth selection and
// psychoacoustic model setup all happen here, fixed for the stream.
func NewEncoder(cfg EncoderConfig) (*Encoder, error) {
	e := &Encoder{}
	if err := e.Reset(cfg); err != nil {
		return nil, err
	}
	return e, nil
}

// Reset re-arms the encoder for a new, independent stream with cfg,
// reusing all internal buffers; this is what backs pcm.EncodeInterleaved. The
// encoder state is about 430 KiB, or 750 KiB with the twoloop and fast coders,
// so pooled reuse matters. An encoder that has run both kinds keeps the buffers
// of both, about 950 KiB.
// Encoding after Reset produces the same bytes as a fresh NewEncoder. On
// error the encoder must not be used.
func (e *Encoder) Reset(cfg EncoderConfig) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	if e.enc == nil {
		ie, err := enc.New(cfg.internal())
		if err != nil {
			return err
		}
		e.enc = ie
	} else if err := e.enc.Reset(cfg.internal()); err != nil {
		return err
	}
	e.cfg = cfg
	e.srIndex = e.enc.SampleRateIndex()
	e.channels = cfg.Channels
	e.shortFrame = false
	return nil
}

// EncodeFrame encodes the next frame of planar float32 PCM in [-1, 1] (one
// slice per channel, up to FrameSize samples each; only the final frame of
// a stream may be shorter, and it is zero-padded) and appends the encoded
// access unit to dst, returning the extended slice. It is append-style
// like strconv.AppendInt: allocation-free when dst has capacity, except for a
// few small analysis windows the process caches on first use.
//
// The returned bytes are one RAW access unit, not a self-framing stream:
// concatenating raw access units produces a byte stream no decoder
// accepts. Wrap each access unit in an ADTS header (AppendADTSHeader), or
// mux the access units into a container (MP4/M4A) using
// AudioSpecificConfig for the decoder configuration. The pcm package is the
// right layer for almost all callers either way: pcm.Encoder does the ADTS
// framing automatically, and pcm.FrameEncoder reports raw access units for a
// muxer, both from interleaved integer PCM.
//
// The encoder delays output by one frame (encoder priming): the first call
// appends nothing. This shifts the decoded output later by EncoderDelay samples
// per channel, which a muxer trims (see EncoderDelay). Pass nil samples to
// drain; each nil call appends one remaining access unit until Drained reports
// true:
//
//	for !e.Drained() {
//	    dst, err = e.EncodeFrame(dst, nil)
//	}
//
// Finite samples outside [-1, 1] are accepted, but their level is not kept: a
// frame that peaks above 0.95 is scaled down, by a factor that changes from frame
// to frame, and can still decode clipped or with a burst where the level changes.
// Scale integer samples to [-1, 1] before the call.
//
// Input containing NaN or Inf returns an error satisfying
// errors.Is(err, ErrInvalidAudio) and appends nothing. The samples are
// checked at ingest, so the error surfaces on the same call that carried
// the bad samples. Finite samples of about 4e8 and more, such as 32-bit integers
// converted without scaling, can overflow the encoder's spectrum and return the
// same error, on a later call. After ErrInvalidAudio the stream is unusable;
// Reset the encoder.
func (e *Encoder) EncodeFrame(dst []byte, samples [][]float32) ([]byte, error) {
	if e.enc == nil {
		return dst, ErrEncoderClosed // zero value or a failed Reset
	}
	if samples != nil {
		if len(samples) != e.channels {
			return dst, fmt.Errorf("go-aac: %d channel slices, want %d", len(samples), e.channels)
		}
		for ch := 1; ch < len(samples); ch++ {
			if len(samples[ch]) != len(samples[0]) {
				return dst, errors.New("go-aac: channel slices differ in length")
			}
		}
		if len(samples[0]) == 0 {
			return dst, errors.New("go-aac: empty frame; pass nil to flush")
		}
		if len(samples[0]) > FrameSize {
			return dst, fmt.Errorf("go-aac: frame of %d samples exceeds FrameSize (%d)", len(samples[0]), FrameSize)
		}
		if e.shortFrame {
			return dst, errors.New("go-aac: audio submitted after a short final frame; Reset to start a new stream")
		}
		if len(samples[0]) < FrameSize {
			e.shortFrame = true // only the final frame of a stream may be short
		}
	}
	out, err := e.enc.EncodeFrame(dst, samples)
	if err != nil {
		if errors.Is(err, enc.ErrInvalidAudio) {
			return dst, ErrInvalidAudio
		}
		return dst, err
	}
	return out, nil
}

// Drained reports whether a drain (EncodeFrame with nil samples) has
// flushed all buffered audio; once true, further nil calls append nothing.
func (e *Encoder) Drained() bool {
	if e.enc == nil {
		return true // an uninitialized encoder has nothing to drain
	}
	return e.enc.Drained()
}

// Delay reports this stream's encoder priming delay in samples per channel:
// the number of leading samples a muxer must trim from the decoded output. It
// feeds an MP4 edit list media_time (scaled to the track timescale, which for
// audio is usually the sample rate) or an iTunSMPB priming field, in samples.
// It always equals
// EncoderDelay for the current encoder, and is exposed as a method so a muxer
// holding an *Encoder can read the delay from the encoder itself. Should a
// future configuration ever make the delay depend on the stream, this accessor
// would keep reporting the correct value without any API change.
func (e *Encoder) Delay() int { return EncoderDelay }

// AudioSpecificConfig returns the MPEG-4 AudioSpecificConfig for this
// stream (2 bytes for AAC-LC), as carried in an MP4 esds box; raw-access-
// unit consumers hand it to their muxer or decoder. It returns a fresh
// copy on every call; callers may retain or mutate it freely. Mirrors
// aacenc.c:put_audio_specific_config @ d09d5afc3a.
func (e *Encoder) AudioSpecificConfig() []byte {
	if e.enc == nil {
		return nil // uninitialized: no config to report
	}
	return appendAudioSpecificConfig(nil, e.srIndex, e.channels)
}

// Stats returns a snapshot of the encoder's tool-usage counters,
// accumulated since NewEncoder or Reset. Call it after draining for
// whole-stream numbers.
func (e *Encoder) Stats() Stats {
	if e.enc == nil {
		return Stats{}
	}
	st := e.enc.Stats()
	return statsFromInternal(&st)
}
