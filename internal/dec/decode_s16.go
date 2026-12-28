// SPDX-License-Identifier: LGPL-2.1-or-later

package dec

import "encoding/binary"

// frameSamples is the per-channel time-domain sample count of one AAC-LC
// frame (1024). Every reconstructed frame emits exactly this many
// inter-channel samples.
const frameSamples = 1024

// AppendS16 decodes one access unit and appends the frame's reconstructed
// interleaved little-endian signed 16-bit PCM to dst, returning the extended
// slice and the number of inter-channel samples emitted (frameSamples on
// success). It runs the full DecodeFrame parse followed by the internal
// reconstruction pass, so the pcm package reaches PCM without touching the
// unexported reconstruct.
//
// The S16 samples are the C decoder's S32P output (clip_output) arithmetic-shifted
// right by 16, computed in one step by s16. That conversion is proven byte-identical
// to "ffmpeg -bitexact -c:a aac_fixed -f s16le" (plan-d2 section 6): swresample
// under BITEXACT is a plain truncating >>16 with no dither, and clip_output
// already baked in the round-to-nearest bias.
//
// On a decode error dst is returned unmodified with a zero sample count and
// the wrapped error; the caller (pcm.Decoder) decides whether the error ends
// the stream or is skipped. The decoder's cross-frame state (window history,
// overlap buffers, PNS) is then as it was before the call, except that a first
// ADTS frame's header configuration stays latched.
func (d *Decoder) AppendS16(dst, pkt []byte) (out []byte, samples int, err error) {
	return d.appendS16(dst, pkt, nil)
}

// appendS16 is AppendS16 with the stage taps of reconstruct.
func (d *Decoder) appendS16(dst, pkt []byte, taps *reconTaps) (out []byte, samples int, err error) {
	if err := d.DecodeFrame(pkt); err != nil {
		return dst, 0, err
	}
	d.reconstruct(taps)
	return d.appendElemsS16(dst), frameSamples, nil
}

// SkipFrame parses one access unit and advances the cross-frame state past it
// without reconstructing its audio. The window history and the PNS generator end
// up as AppendS16 would leave them. The overlap buffers of the unit's elements
// are cleared, as the C decoder's flush does on a seek
// (libavcodec/aac/aacdec.c:556-570 @ d09d5afc3a), because the overlap they hold
// belongs to an earlier unit.
//
// On error the state is as AppendS16 leaves it on error. A unit that parses but
// lists no channel element returns nil and keeps the overlap and the generator,
// which is why the loop walks Elems rather than the che grid. On an ADTS decoder
// such a first unit still latches its header's configuration; pcm.FrameDecoder
// rolls that back.
func (d *Decoder) SkipFrame(pkt []byte) error {
	if err := d.DecodeFrame(pkt); err != nil {
		return err
	}
	for i := range d.Elems {
		e := &d.Elems[i]
		d.skipNoise(&e.CPE.Ch[0])
		clear(e.CPE.Ch[0].Saved[:512])
		if e.Type == TypeCPE {
			d.skipNoise(&e.CPE.Ch[1])
			clear(e.CPE.Ch[1].Saved[:512])
		}
	}
	return nil
}

// Channels reports the decoded channel count (1 or 2 for AAC-LC mono/stereo).
// It is valid once the decoder is configured (always for NewRaw; after the
// first DecodeFrame for NewADTS) and returns 0 before that.
func (d *Decoder) Channels() int {
	if !d.configured {
		return 0
	}
	return d.cfg.ChanConfig
}

// appendElemsS16 appends the interleaved S16 PCM of the frame's decoded audio
// elements (in bitstream order, from Elems) to dst. For an AAC-LC mono stream
// Elems holds one SCE (one channel); for a stereo stream one CPE (L then R
// interleaved per sample). reconstruct has already written each channel's time
// samples into SCE.Output; only DSE/FIL are absent from Elems, so every listed
// element is audio.
func (d *Decoder) appendElemsS16(dst []byte) []byte {
	for i := range d.Elems {
		e := &d.Elems[i]
		if e.Type == TypeCPE {
			dst = appendInterleavedS16(dst,
				e.CPE.Ch[0].Output[:frameSamples],
				e.CPE.Ch[1].Output[:frameSamples])
		} else {
			dst = appendMonoS16(dst, e.CPE.Ch[0].Output[:frameSamples])
		}
	}
	return dst
}

// growS16 extends dst by n S16 samples (2*n bytes), reusing capacity once the
// backing buffer is warmed up. It returns the grown slice and the write index
// where the new samples begin.
func growS16(dst []byte, n int) (out []byte, idx int) {
	oldLen := len(dst)
	newLen := oldLen + 2*n
	if cap(dst) < newLen {
		grown := make([]byte, newLen)
		copy(grown, dst)
		return grown, oldLen
	}
	return dst[:newLen], oldLen
}

// s16 is clip_output (aacdec_dsp_template.c:604-617, USE_FIXED branch @ d09d5afc3a)
// and the S32P to S16 shift in one step: (sat(v*128) + 0x8000) >> 16 equals
// sat16((v + 256) >> 9). The shift is split so that v + 256 cannot wrap.
func s16(v int32) uint16 {
	v = (v>>8 + 1) >> 1
	return uint16(int16(max(min(v, 32767), -32768)))
}

// appendMonoS16 appends one channel of time samples as little-endian S16.
func appendMonoS16(dst []byte, ch []int32) []byte {
	dst, idx := growS16(dst, len(ch))
	packMonoS16(dst[idx:], ch)
	return dst
}

// appendInterleavedS16 appends two equal-length channels (L, R) of time samples as
// interleaved little-endian S16: L0,R0,L1,R1,... matching the oracle's s16le
// channel order.
func appendInterleavedS16(dst []byte, l, r []int32) []byte {
	n := min(len(l), len(r))
	dst, idx := growS16(dst, 2*n)
	packStereoS16(dst[idx:], l[:n], r[:n])
	return dst
}

// packMonoS16Scalar writes s16 of each sample of ch to b, which holds 2*len(ch)
// bytes. It and packStereoS16Scalar are the canonical scalar kernels; packMonoS16
// and packStereoS16 are the per-build dispatch (packs16_noasm.go and
// packs16_simd.go). TestS16 gates the default build against them, and
// FuzzDecodeFrame compares its output for whole frames with clipOutput.
func packMonoS16Scalar(b []byte, ch []int32) {
	for i, v := range ch {
		binary.LittleEndian.PutUint16(b[2*i:2*i+2], s16(v))
	}
}

// packStereoS16Scalar writes s16 of each sample of l and r to b, interleaved. l and
// r have the same length and b holds four bytes for each pair.
func packStereoS16Scalar(b []byte, l, r []int32) {
	r = r[:len(l)]
	for i, v := range l {
		binary.LittleEndian.PutUint32(b[4*i:4*i+4], uint32(s16(v))|uint32(s16(r[i]))<<16)
	}
}
