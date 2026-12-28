// SPDX-License-Identifier: LGPL-2.1-or-later

package dec

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/tphakala/go-aac/internal/bits"
	"github.com/tphakala/go-aac/internal/tables"
)

// decodeOneBand runs decodeSpectrum over a single band of codebook cb.
func decodeOneBand(r *bits.Reader, sce *SCE, cb, width int) error {
	sce.ICS = ICSInfo{NumWindowGroups: 1, GroupLen: [8]int{1}, MaxSFB: 1, SWBOffset: []uint16{0, uint16(width)}}
	sce.BandType[0] = uint8(cb)
	return decodeSpectrum(r, sce, nil)
}

// FuzzSpectralBandEquiv compares the band decoders with the bit-at-a-time
// reference on any input: coefficients (those written before an error too), error,
// final position and overread state.
func FuzzSpectralBandEquiv(f *testing.F) {
	r := rand.New(rand.NewPCG(1, 2))
	for i := range 44 {
		data := make([]byte, 150>>(i/11)) // the shorter ones end in the padding
		for j := range data {
			data[j] = byte(r.Uint32())
			if i >= 33 {
				data[j] |= byte(r.Uint32()) // long runs of ones, for the escape limit
			}
		}
		f.Add(uint8(i%11), uint8(23), uint16(i), data)
	}
	f.Add(uint8(10), uint8(0), uint16(24), []byte{}) // starts at the end
	f.Fuzz(func(t *testing.T, book, quads uint8, start uint16, data []byte) {
		cb, width := 1+int(book)%11, 4*(1+int(quads)%24)
		skip := int(start) % (8*len(data) + 1)
		r := bits.NewReader(data)
		r.Skip(skip)
		var sce SCE
		err := decodeOneBand(r, &sce, cb, width)

		ref := &refReader{buf: data, pos: skip}
		var want [1024]int32
		wantErr := refBand(ref, cb, want[:width])
		if (err == nil) != (wantErr == nil) || err != nil && err.Error() != wantErr.Error() {
			t.Fatalf("codebook %d: error %v, want %v", cb, err, wantErr)
		}
		if sce.QCoefs != want {
			t.Fatalf("codebook %d: coefficients %v, want %v", cb, sce.QCoefs[:width], want[:width])
		}
		if err == nil && (r.Pos() != ref.pos || (r.Err() != nil) != ref.over) {
			t.Fatalf("codebook %d: at bit %d (%v), want %d (overread %v)", cb, r.Pos(), r.Err(), ref.pos, ref.over)
		}
	})
}

// TestEscapePrefix pins the escape length limit: up to eight leading ones are
// legal (13-bit values), nine are invalid data. The pair with the escapes is the
// last thing in the buffer and starts at every bit offset, so the longest one, 49
// bits, is also read from the tail of the window. TestWindow in internal/bits pins
// the full depth.
func TestEscapePrefix(t *testing.T) {
	esc := slices.IndexFunc(tables.CodebookVectorIdx[10], func(s uint16) bool { return s>>8&3 == 3 })
	zero := slices.Index(tables.CodebookVectorIdx[10], 0)
	for i := range 10 * 10 * 8 {
		prefix, start := [2]int{i / 80, i / 8 % 10}, i%8
		w := bits.NewWriter(nil)
		w.Put(start, 0)
		w.Put(int(tables.SpectralBits[10][zero]), uint32(tables.SpectralCodes[10][zero]))
		w.Put(int(tables.SpectralBits[10][esc]), uint32(tables.SpectralCodes[10][esc]))
		w.Put(2, 0b01) // the second value is negative
		for _, n := range prefix {
			w.Put(n+1, 1<<(n+1)-2)
			w.Put(n+4, 1<<(n+4)-1)
		}
		r := bits.NewReader(w.Flush())
		r.Skip(start)
		var sce SCE
		err := decodeOneBand(r, &sce, 11, 4)
		if max(prefix[0], prefix[1]) > 8 {
			if !errors.Is(err, ErrInvalidData) {
				t.Errorf("prefixes %v at bit %d: error %v, want ErrInvalidData", prefix, start, err)
			}
			continue
		}
		want := [4]int32{0, 0, 1<<(prefix[0]+5) - 1, 1 - 1<<(prefix[1]+5)}
		if got := [4]int32(sce.QCoefs[:4]); err != nil || r.Err() != nil || got != want {
			t.Errorf("prefixes %v at bit %d: %v, errors %v and %v, want %v", prefix, start, got, err, r.Err(), want)
		}
	}
}

// TestDequantBand compares dequantBand with vector_pow43 and subband_scale for
// every tonal scalefactor and every magnitude a stream can produce (8191 plus four
// pulses of 15), so the table index mask, the wrapping results at high scalefactors
// and the zero arm are all covered. Scales below -255 cannot come from a stream;
// they reach the arm that leaves the cube roots unscaled.
func TestDequantBand(t *testing.T) {
	const maxQ = 8260
	src := make([]int32, 0, 2*maxQ+4)
	src = append(src, -1<<31, -1<<31+1, 1<<31-1)
	for x := int32(-maxQ); x <= maxQ; x++ {
		src = append(src, x)
	}
	got, want := make([]int32, len(src)), make([]int32, len(src))
	for scale := 0; scale >= -280; scale-- {
		for i := range got {
			got[i] = 1 // the arm for the lowest scalefactors has to write its zeros
		}
		dequantBand(got, src, scale)
		vectorPow43(want, src)
		subbandScale(want, want, scale, 34, len(want))
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("scale %d, x %d: got %d, want %d", scale, src[i], got[i], want[i])
			}
		}
	}
}

// TestS16 compares s16 with clip_output and the shift to 16 bits, and the
// dispatched mono and stereo output with s16. The result steps at every v that is
// 256 above a multiple of 512, so the values on both sides of each multiple of 256
// up to past full scale decide every step. The rest sweeps the int32 range and its
// ends, where v + 256 would wrap.
func TestS16(t *testing.T) {
	in := make([]int32, 0, 400_000)
	for v := int32(-1<<24 - 1024); v <= 1<<24+1024; v += 256 {
		in = append(in, v-1, v)
	}
	for v := int64(-1 << 31); v < 1<<31; v += 65521 {
		in = append(in, int32(v))
	}
	for d := range int32(1024) {
		in = append(in, -1<<31+d, 1<<31-1-d)
	}
	for _, v := range in {
		if got, want := int16(s16(v)), int16(clipOutput(v)>>16); got != want {
			t.Fatalf("s16(%d) = %d, want %d", v, got, want)
		}
	}

	want := make([]byte, 2*len(in))
	packMonoS16Scalar(want, in)
	if !bytes.Equal(appendMonoS16(nil, in), want) {
		t.Error("appendMonoS16 differs from packMonoS16Scalar")
	}
	right := slices.Clone(in)
	slices.Reverse(right)
	want = make([]byte, 4*len(in))
	packStereoS16Scalar(want, in, right)
	if !bytes.Equal(appendInterleavedS16(nil, in, right), want) {
		t.Error("appendInterleavedS16 differs from packStereoS16Scalar")
	}
}

// checkedAppendS16 is AppendS16 with every fused step compared with its reference.
func checkedAppendS16(t *testing.T, d *Decoder, pkt []byte) error {
	t.Helper()
	pcm, _, err := d.appendS16(nil, pkt, &reconTaps{afterDequant: func(ty, id, ch int, coeffs []int32) {
		sce := &d.che[ty][id].Ch[ch]
		base, idx := 0, 0
		var want [128]int32
		for g := range sce.ICS.NumWindowGroups {
			for b := range sce.ICS.MaxSFB {
				lo, hi := int(sce.ICS.SWBOffset[b]), int(sce.ICS.SWBOffset[b+1])
				for w := range sce.ICS.GroupLen[g] {
					p := base + w*128
					if bt := sce.BandType[idx]; bt == ZeroBT || bt >= NoiseBT {
						continue
					}
					vectorPow43(want[:], sce.QCoefs[p+lo:p+hi])
					subbandScale(want[:], want[:], int(sce.SF[idx]), 34, hi-lo)
					if !slices.Equal(coeffs[p+lo:p+hi], want[:hi-lo]) {
						t.Fatalf("channel %d band %d: %v, want %v", ch, idx, coeffs[p+lo:p+hi], want[:hi-lo])
					}
				}
				idx++
			}
			base += sce.ICS.GroupLen[g] * 128
		}
	}})
	if err != nil {
		return err
	}
	for _, e := range d.Elems {
		nch := 1
		if e.Type == TypeCPE {
			nch = 2
		}
		for i := range frameSamples {
			for c := range nch {
				got := int16(binary.LittleEndian.Uint16(pcm[2*(i*nch+c):]))
				if want := int16(clipOutput(e.CPE.Ch[c].Output[i]) >> 16); got != want {
					t.Fatalf("sample %d channel %d: %d, want %d", i, c, got, want)
				}
			}
		}
		pcm = pcm[2*nch*frameSamples:]
	}
	if len(pcm) != 0 {
		t.Fatalf("%d bytes of PCM too many", len(pcm))
	}
	return nil
}
