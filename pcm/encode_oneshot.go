// SPDX-License-Identifier: LGPL-2.1-or-later

package pcm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
)

// errNilContext reports a nil context passed to EncodeInterleavedContext.
var errNilContext = errors.New("go-aac/pcm: nil context")

// encoderPool recycles Encoders for the one-shot helpers so back-to-back
// calls reuse the large internal state (the low-level encoder
// is about 650 KiB) instead of re-allocating it. Every Get is paired with
// a Reset before any encoding, so a recycled encoder never carries state
// from a prior call. Mirrors go-flac pcm.EncodeInterleaved and go-opus
// oggopus.EncodeInterleaved.
var encoderPool = sync.Pool{New: func() any { return new(Encoder) }}

// EncodeInterleaved encodes a complete interleaved little-endian PCM
// buffer to an ADTS stream on w in a single call, centralizing the
// NewEncoder/Write/Close sequence. It draws an Encoder from an internal
// sync.Pool, so repeated calls are allocation-light, and it is safe for
// concurrent use.
//
// Unlike Write, the one-shot buffer must hold a whole number of
// inter-channel samples for cfg; a trailing partial sample is an error
// before any sink write (go-flac semantics).
//
// EncodeInterleaved cannot be canceled; EncodeInterleavedContext is the
// cancellable form.
func EncodeInterleaved(w io.Writer, cfg Config, pcm []byte) error {
	return EncodeInterleavedContext(context.Background(), w, cfg, pcm)
}

// EncodeInterleavedContext is EncodeInterleaved with cancellation. It checks
// ctx before each input frame (aac.FrameSize samples per channel) and once
// more before the stream is closed. Close still encodes up to three frames
// after that last check: the zero-padded final frame and two that drain the
// encoder.
//
// On cancellation it returns an error wrapping ctx.Err(), so errors.Is
// matches context.Canceled or context.DeadlineExceeded. The stream is written
// to w as it is encoded, so a canceled call can leave the frames completed so
// far on w. They are whole ADTS frames, and ADTS has no end-of-stream marker,
// so the result looks like a valid shorter stream; the caller should discard
// it. A call whose ctx is already done writes nothing. A cancel that lands
// after the last check is not reported: the stream on w is then complete and
// the call returns nil.
//
// A bad Config, a pcm length that is not a whole number of samples, a nil w
// and a nil ctx are reported before ctx is consulted.
func EncodeInterleavedContext(ctx context.Context, w io.Writer, cfg Config, pcm []byte) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	stride := cfg.BitDepth / 8 * cfg.Channels
	if len(pcm)%stride != 0 {
		return fmt.Errorf("go-aac/pcm: %d bytes is not a whole number of %d-byte samples", len(pcm), stride)
	}
	e, _ := encoderPool.Get().(*Encoder)
	defer encoderPool.Put(e)
	return encodeInterleaved(ctx, e, w, cfg, pcm)
}

// encodeInterleaved runs the one-shot on e, which the caller owns: a pooled
// Encoder in production, a known one in tests. It feeds one input frame per
// Write so ctx is checked at frame granularity; whole frames take Write's
// no-copy path and the final short chunk lands in the carry for Close, so the
// output equals a single Write of pcm. Whatever the outcome, e is released on
// return, so an encoder going back to the pool holds no caller state.
func encodeInterleaved(ctx context.Context, e *Encoder, w io.Writer, cfg Config, pcm []byte) error {
	defer e.release()
	if err := e.Reset(w, cfg); err != nil { // rejects a nil w
		return err
	}
	if ctx == nil {
		return errNilContext
	}
	for len(pcm) > 0 {
		if err := ctx.Err(); err != nil {
			return encodeCanceled(err)
		}
		n := min(len(pcm), e.fe.frameBytes)
		if _, err := e.Write(pcm[:n]); err != nil {
			return err
		}
		pcm = pcm[n:]
	}
	if err := ctx.Err(); err != nil {
		return encodeCanceled(err)
	}
	return e.Close()
}

// encodeCanceled wraps a context error with the package prefix.
func encodeCanceled(err error) error {
	return fmt.Errorf("go-aac/pcm: encode canceled: %w", err)
}
