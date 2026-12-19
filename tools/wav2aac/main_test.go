// SPDX-License-Identifier: LGPL-2.1-or-later

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"slices"
	"testing"

	"github.com/tphakala/go-aac/internal/quality"
)

// TestReadWAVHeaderHugeChunkSize pins the two faults a chunk declaring
// MaxInt32 bytes used to cause: a fmt body allocated at the declared size, and
// a pad byte that wrapped the size negative on a 32-bit build.
func TestReadWAVHeaderHugeChunkSize(t *testing.T) {
	var buf bytes.Buffer
	if err := quality.WriteWAV16(&buf, 44100, [][]float64{{0}}); err != nil {
		t.Fatal(err)
	}
	wav := buf.Bytes()
	const fmtOff = 12 // the fmt chunk follows the 12-byte RIFF/WAVE header

	t.Run("fmt", func(t *testing.T) {
		in := bytes.Clone(wav)
		binary.LittleEndian.PutUint32(in[fmtOff+4:], math.MaxInt32)
		// An EOF here means the body was allocated and read before the size was
		// checked.
		if _, _, _, _, err := readWAVHeader(bytes.NewReader(in)); err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("err = %v, want the declared size rejected before the body is read", err)
		}
	})
	// Bites on a 32-bit build only: there the wrapped size made io.CopyN skip
	// nothing, so the chunks after the JUNK header were parsed. A 64-bit build
	// never wrapped and always reports the truncated body.
	t.Run("skipped chunk", func(t *testing.T) {
		junk := binary.LittleEndian.AppendUint32([]byte("JUNK"), math.MaxInt32)
		in := slices.Concat(wav[:fmtOff], junk, wav[fmtOff:])
		if _, _, _, _, err := readWAVHeader(bytes.NewReader(in)); err == nil {
			t.Fatal("chunks inside the declared JUNK body were parsed")
		}
	})
}

// TestReadWAVHeaderLargestFmtChunk: the largest fmt chunk WAVEFORMATEX can
// describe is still read, with its pad byte, up to the data chunk after it.
func TestReadWAVHeaderLargestFmtChunk(t *testing.T) {
	var buf bytes.Buffer
	if err := quality.WriteWAV16(&buf, 44100, [][]float64{{0}}); err != nil {
		t.Fatal(err)
	}
	wav := buf.Bytes()
	const fmtBody, dataOff = 20, 36 // offsets in WriteWAV16's 44-byte header
	const size = 18 + 65535
	in := slices.Concat(wav[:dataOff], make([]byte, size+1-(dataOff-fmtBody)), wav[dataOff:])
	binary.LittleEndian.PutUint32(in[fmtBody-4:], size)
	rate, channels, bits, dataLen, err := readWAVHeader(bytes.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if rate != 44100 || channels != 1 || bits != 16 || dataLen != 2 {
		t.Fatalf("got %d Hz, %d ch, %d bits, %d data bytes, want 44100, 1, 16, 2", rate, channels, bits, dataLen)
	}
}
