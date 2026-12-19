// SPDX-License-Identifier: LGPL-2.1-or-later

package pcm

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	aac "github.com/tphakala/go-aac"
)

// countingCtx reports cancelErr from its k-th Err call onward (counting from
// zero), so a test can cancel at one exact check point without timing.
type countingCtx struct {
	context.Context
	k         int
	cancelErr error
	calls     int
}

func (c *countingCtx) Err() error {
	n := c.calls
	c.calls++
	if n >= c.k {
		return c.cancelErr
	}
	return nil
}

// TestEncodeInterleavedContextCancel cancels at each kind of check point. The
// input is 3 whole frames plus 100 samples, so the checks are: 0 to 2 before a
// whole frame, 3 before the partial chunk, 4 before Close. The encoder holds
// back one frame (priming), so k whole frames fed leave k-1 on the sink.
func TestEncodeInterleavedContextCancel(t *testing.T) {
	cfg := Config{SampleRate: 48000, BitDepth: 16, Channels: 2, Bitrate: 128000}
	pcm := genPCM16(3*aac.FrameSize+100, cfg.Channels)
	var full bytes.Buffer
	if err := EncodeInterleaved(&full, cfg, pcm); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		k      int
		cause  error
		frames int
	}{
		{"already canceled", 0, context.Canceled, 0},
		{"mid stream", 2, context.DeadlineExceeded, 1},
		{"before the partial chunk", 3, context.Canceled, 2},
		{"before Close", 4, context.Canceled, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &countingCtx{Context: t.Context(), k: tc.k, cancelErr: tc.cause}
			e := new(Encoder)
			var w bytes.Buffer
			err := encodeInterleaved(ctx, e, &w, cfg, pcm)
			if !errors.Is(err, tc.cause) {
				t.Fatalf("err = %v, want it to wrap %v", err, tc.cause)
			}
			if ctx.calls != tc.k+1 {
				t.Errorf("ctx checked %d times, want %d", ctx.calls, tc.k+1)
			}
			// splitADTS fails on a stream cut inside a frame.
			if got := len(splitADTS(t, w.Bytes())); got != tc.frames {
				t.Errorf("sink holds %d frames, want %d", got, tc.frames)
			}
			if !bytes.HasPrefix(full.Bytes(), w.Bytes()) {
				t.Error("canceled output is not a prefix of the full stream")
			}
			if e.w != nil {
				t.Error("encoder still references the caller's writer")
			}
			if _, err := e.Write(pcm); !errors.Is(err, aac.ErrEncoderClosed) {
				t.Errorf("Write on the released encoder = %v, want ErrEncoderClosed", err)
			}

			// The same encoder must carry nothing over from the canceled call,
			// the buffered partial chunk of the last case included.
			var again bytes.Buffer
			if err := encodeInterleaved(t.Context(), e, &again, cfg, pcm); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(again.Bytes(), full.Bytes()) {
				t.Error("reused encoder output differs from a fresh encode")
			}
		})
	}
}

// TestEncodeInterleavedContextCancelAfterLastCheck: once the last check has
// passed the stream is completed, so a later cancel is not reported.
func TestEncodeInterleavedContextCancelAfterLastCheck(t *testing.T) {
	cfg := Config{SampleRate: 48000, BitDepth: 16, Channels: 1, Bitrate: 96000}
	pcm := genPCM16(2*aac.FrameSize, cfg.Channels)
	var full, w bytes.Buffer
	if err := EncodeInterleaved(&full, cfg, pcm); err != nil {
		t.Fatal(err)
	}
	ctx := &countingCtx{Context: t.Context(), k: 3, cancelErr: context.Canceled}
	if err := EncodeInterleavedContext(ctx, &w, cfg, pcm); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if !bytes.Equal(w.Bytes(), full.Bytes()) {
		t.Error("output differs from EncodeInterleaved")
	}
}

// TestEncodeInterleavedContextCancelEmptyInput: with no input frame to check
// before, the check ahead of Close still reports the cancel, and the
// all-silence frame Close would write stays off the sink.
func TestEncodeInterleavedContextCancelEmptyInput(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var w bytes.Buffer
	err := EncodeInterleavedContext(ctx, &w, Config{SampleRate: 48000, BitDepth: 16, Channels: 1}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if w.Len() != 0 {
		t.Errorf("wrote %d bytes after cancellation", w.Len())
	}
}

// TestEncodeInterleavedContextSinkError: a sink failure in the middle of the
// input ends the encode at that frame and is returned as the sink reported it.
func TestEncodeInterleavedContextSinkError(t *testing.T) {
	cfg := Config{SampleRate: 48000, BitDepth: 16, Channels: 1, Bitrate: 96000}
	w := &failingWriter{after: 1}
	err := EncodeInterleavedContext(t.Context(), w, cfg, genPCM16(5*aac.FrameSize, cfg.Channels))
	if err == nil || err.Error() != "sink failed" {
		t.Fatalf("err = %v, want the sink error", err)
	}
	if w.n != 2 {
		t.Errorf("sink written %d times, want 2 (stop at the first failure)", w.n)
	}
}

// TestEncodeInterleavedContextValidation: argument errors are reported before
// the context is consulted, and a nil context is an error, not a panic.
func TestEncodeInterleavedContextValidation(t *testing.T) {
	valid := Config{SampleRate: 48000, BitDepth: 16, Channels: 2}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		w    io.Writer
		cfg  Config
		pcm  []byte
		want string
	}{
		{"bad config", canceled, io.Discard, Config{}, nil, Config{}.validate().Error()},
		{"partial sample", canceled, io.Discard, valid, make([]byte, 3), "go-aac/pcm: 3 bytes is not a whole number of 4-byte samples"},
		{"nil writer", canceled, nil, valid, make([]byte, 4), "go-aac/pcm: nil writer"},
		{"nil context", nil, io.Discard, valid, make([]byte, 4), errNilContext.Error()},
		{"nil writer and context", nil, nil, valid, make([]byte, 4), "go-aac/pcm: nil writer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := EncodeInterleavedContext(tc.ctx, tc.w, tc.cfg, tc.pcm)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
