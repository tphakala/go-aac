// SPDX-License-Identifier: LGPL-2.1-or-later

// Package dec implements the AAC-LC decoder, ported from the fixed-point
// flavor of FFmpeg's AAC decoder (libavcodec/aac/ @ d09d5afc3a). Decoder
// phase D0 covers the bitstream layer: ADTS and AudioSpecificConfig
// parsing, the raw_data_block element loop, and symbol-level decoding of
// section data, scalefactors, TNS/pulse side info and quantized spectral
// coefficients. Dequantization, the IMDCT and the tool synthesis arrive in
// later phases.
package dec

import (
	"errors"
	"fmt"
)

// Sentinel errors. DecodeFrame wraps them with context via fmt.Errorf %w.
var (
	// ErrSync reports a missing ADTS syncword. Mirrors
	// AAC_PARSE_ERROR_SYNC (libavcodec/adts_header.h @ d09d5afc3a).
	ErrSync = errors.New("dec: ADTS syncword not found")
	// ErrInvalidData reports a malformed bitstream. Mirrors
	// AVERROR_INVALIDDATA returns of the C decoder.
	ErrInvalidData = errors.New("dec: invalid data")
	// ErrUnsupported reports well-formed input the decoder does not
	// support yet (non-LC object types, channel configs > 2, PCE, CCE,
	// 960-sample frames, mid-stream config changes).
	ErrUnsupported = errors.New("dec: unsupported")
	// ErrUnsupportedSBR reports HE-AAC (AAC-LC + SBR): the stream signals SBR
	// in the AudioSpecificConfig or a leading fill element. It wraps
	// ErrUnsupported, and ErrUnsupportedPS wraps it in turn, so a caller can
	// test errors.Is(err, ErrUnsupportedSBR) to catch the whole HE-AAC family
	// (SBR and SBR+PS) and fall back to an external decoder deliberately.
	ErrUnsupportedSBR = fmt.Errorf("%w: SBR (HE-AAC)", ErrUnsupported)
	// ErrUnsupportedPS reports HE-AACv2 (AAC-LC + SBR + PS). Because PS implies
	// SBR it wraps ErrUnsupportedSBR (and thus ErrUnsupported); test
	// ErrUnsupportedPS to distinguish HE-AACv2 from plain HE-AAC. PS is
	// detected only when signalled in the ASC; an ADTS HE-AACv2 stream whose
	// SBR is found in a fill element surfaces as ErrUnsupportedSBR.
	ErrUnsupportedPS = fmt.Errorf("%w + PS (HE-AACv2)", ErrUnsupportedSBR)
)

// Raw data block element types. Mirror enum RawDataBlockType
// (libavcodec/aac.h @ d09d5afc3a).
const (
	TypeSCE = iota
	TypeCPE
	TypeCCE
	TypeLFE
	TypeDSE
	TypePCE
	TypeFIL
	TypeEnd
)

// Band types. Mirror enum BandType (libavcodec/aac.h @ d09d5afc3a).
const (
	ZeroBT      = 0
	EscBT       = 11
	ReservedBT  = 12
	NoiseBT     = 13
	IntensityBT = 15
)

// Scalefactor constants. Mirror libavcodec/aac.h @ d09d5afc3a.
const (
	scaleDiffZero = 60  // SCALE_DIFF_ZERO
	noisePre      = 256 // NOISE_PRE
	noisePreBits  = 9   // NOISE_PRE_BITS
	noiseOffset   = 90  // NOISE_OFFSET
)

// Window sequences. Mirror enum WindowSequence (libavcodec/aac.h
// @ d09d5afc3a).
const (
	OnlyLongSequence = iota
	LongStartSequence
	EightShortSequence
	LongStopSequence
)

// maxElemID sizes the channel-element maps. The C sizes che[4][MAX_ELEM_ID]
// with MAX_ELEM_ID 64 (libavcodec/aac.h @ d09d5afc3a) because USAC needs
// the headroom; GA syntax reads element_instance_tag as 4 bits
// (decode_frame_ga @ d09d5afc3a), so 16 covers every reachable index here.
const maxElemID = 16

// tnsMaxOrder is TNS_MAX_ORDER (libavcodec/aac.h @ d09d5afc3a): the array
// bound of TNS filters. The order VALUES are further limited to 12 (long)
// and 7 (short) for AAC-LC by ff_aac_decode_tns.
const tnsMaxOrder = 20

// ICSInfo carries individual_channel_stream configuration. Mirrors struct
// IndividualChannelStream (libavcodec/aac/aacdec.h @ d09d5afc3a), symbol
// fields only.
type ICSInfo struct {
	WindowSequence   [2]int
	UseKBWindow      [2]int
	MaxSFB           int
	NumWindows       int
	NumWindowGroups  int
	GroupLen         [8]int
	NumSWB           int
	SWBOffset        []uint16
	TNSMaxBands      int
	PredictorPresent bool
}

// TNSData carries parsed temporal noise shaping side info. Mirrors struct
// TemporalNoiseShaping (libavcodec/aac/aacdec.h @ d09d5afc3a); CoefFixed
// holds the Q31 coefficients the fixed decoder derives at parse time.
type TNSData struct {
	Present   bool
	NFilt     [8]int
	Length    [8][4]int
	Order     [8][4]int
	Direction [8][4]int
	CoefFixed [8][4][tnsMaxOrder]int32
}

// Pulse carries pulse_data. Mirrors struct Pulse (libavcodec/aac.h
// @ d09d5afc3a).
type Pulse struct {
	NumPulse int
	Pos      [4]int
	Amp      [4]int
}

// SCE is the per-channel decode state down to quantized spectral symbols.
// Mirrors the symbol-level fields of struct SingleChannelElement
// (libavcodec/aac/aacdec.h @ d09d5afc3a).
type SCE struct {
	ICS          ICSInfo
	TNS          TNSData
	BandType     [128]uint8
	SFO          [128]int32
	SF           [128]int32
	QCoefs       [1024]int32
	Pulse        Pulse
	PulsePresent bool

	// D1 reconstruction state. Coeffs is the dequantized spectrum the
	// IMDCT consumes (the C dequantizes coeffs in place; D2 wires QCoefs
	// -> Coeffs). Saved mirrors SingleChannelElement.saved_fixed[1536]
	// (LC uses the first 512 entries); Output holds the frame's 1024
	// time-domain samples before clip_output, which s16 applies (the C clips
	// them in the AVFrame buffer).
	Coeffs [1024]int32
	Saved  [1536]int32
	Output [1024]int32
}

// dequantScalefactors derives the fixed-point scalefactors from the parsed
// offsets. Mirrors the USE_FIXED branch of dequant_scalefactors
// (libavcodec/aac/aacdec_dsp_template.c @ d09d5afc3a); pure integer math,
// needed at the symbol level because the pulse block tests sf[idx].
func (sce *SCE) dequantScalefactors() {
	ics := &sce.ICS
	idx := 0
	for g := range ics.NumWindowGroups {
		for sfb := 0; sfb < ics.MaxSFB; sfb, idx = sfb+1, idx+1 {
			// Every arm is transcribed verbatim from the C's USE_FIXED
			// switch, arithmetic left deliberately unreduced. The
			// intensity arm mirrors the C literal
			// "sf[idx] = 100 - (sfo[idx] + 100)" (aacdec_dsp_template.c
			// dequant_scalefactors @ d09d5afc3a). It reduces to
			// -sfo[idx], but it is kept in the C's exact form so this
			// stays diffable against the oracle token for token. Do not
			// "simplify" it to "100 - sfo[idx]": that changes the value
			// (a spurious +100) and is the off-by-100 a reviewer will
			// wrongly flag. The form here matches the pinned C exactly.
			switch sce.BandType[g*ics.MaxSFB+sfb] {
			case ZeroBT:
				sce.SF[idx] = 0
			case IntensityBT, IntensityBT - 1:
				sce.SF[idx] = 100 - (sce.SFO[idx] + 100)
			case NoiseBT:
				sce.SF[idx] = -(100 + sce.SFO[idx])
			default:
				sce.SF[idx] = -sce.SFO[idx] - 100
			}
		}
	}
}

// CPE is a channel element: one or two SCEs plus the CPE-only mid/side
// mask. Mirrors struct ChannelElement (libavcodec/aac/aacdec.h
// @ d09d5afc3a).
type CPE struct {
	MSMask [128]uint8
	Ch     [2]SCE

	// D2 reconstruction bookkeeping. present marks the element as decoded in
	// the current frame (ChannelElement.present, spectral_to_sample gating).
	// commonWindow and msPresent carry decode_cpe's stereo-tool flags to the
	// reconstruction pass; MaxSFBSte mirrors ChannelElement.max_sfb_ste
	// (set to ch[0].ics.max_sfb by decode_mid_side_stereo, aacdec.c:1741).
	present      bool
	commonWindow bool
	msPresent    int
	MaxSFBSte    int

	// savedWin holds each channel's window history as it was when the current
	// raw_data_block started parsing. decodeFrameGA fills it and DecodeFrame
	// restores it when the block fails to parse.
	savedWin [2]windowHist
}

// windowHist is one channel's window history: the ICS WindowSequence and
// UseKBWindow pairs, where index 0 is the current unit and index 1 the previous
// one. decodeICSInfo shifts them in place and imdctAndWindowing reads index 1.
type windowHist struct{ seq, kb [2]int }

// Config is the decoder configuration established from the first ADTS
// header or from an AudioSpecificConfig. Mirrors the fields of
// MPEG4AudioConfig (libavcodec/mpeg4audio.h @ d09d5afc3a) that AAC-LC
// mono/stereo decoding consumes.
type Config struct {
	ObjectType    int
	SamplingIndex int
	SampleRate    int
	ChanConfig    int
	SBR           int // -1 unsignalled, 0 absent, 1 present
	PS            int
	FrameLenShort bool
}

// Decoder decodes AAC-LC bitstream symbols frame by frame.
type Decoder struct {
	cfg        Config
	adts       bool
	configured bool
	che        [4][maxElemID]*CPE
	// Elems lists the audio channel elements decoded from the last
	// DecodeFrame call in bitstream order.
	Elems []ElemRef

	// D2 reconstruction state. randomState is the PNS generator, seeded once
	// and threaded across every noise band of every frame
	// (ac->random_state, aacdec.c:1353). dsp holds the IMDCT contexts and
	// scratch (init_dsp).
	randomState int32
	dsp         dspState
}

// ElemRef identifies one decoded channel element of a frame.
type ElemRef struct {
	Type int
	ID   int
	CPE  *CPE
}

// NewADTS returns a Decoder for ADTS input; the configuration is taken
// from the first frame header.
func NewADTS() *Decoder {
	return &Decoder{adts: true}
}

// NewRaw returns a Decoder for raw AAC access units configured by the
// given AudioSpecificConfig.
func NewRaw(asc []byte) (*Decoder, error) {
	d := &Decoder{}
	cfg, err := ParseASC(asc)
	if err != nil {
		return nil, err
	}
	if err := d.configure(cfg); err != nil {
		return nil, err
	}
	return d, nil
}

// Config returns the decoder configuration. Valid once configured (always
// for NewRaw; after the first DecodeFrame for NewADTS).
func (d *Decoder) Config() Config { return d.cfg }

// configure validates and applies a parsed configuration, allocating the
// channel elements the config admits. Narrow D0 port of
// ff_aac_set_default_channel_config + che_configure for chan_config 1..2
// (libavcodec/aac/aacdec.c @ d09d5afc3a).
func (d *Decoder) configure(cfg Config) error {
	if cfg.ObjectType != 2 {
		return fmt.Errorf("%w: audio object type %d (only AAC-LC is supported)",
			ErrUnsupported, cfg.ObjectType)
	}
	if cfg.SamplingIndex > 12 {
		return fmt.Errorf("%w: sampling index %d", ErrInvalidData, cfg.SamplingIndex)
	}
	if cfg.FrameLenShort {
		return fmt.Errorf("%w: 960-sample frames", ErrUnsupported)
	}
	// Configure the slot this channel config uses and drop the other, so a
	// pooled decoder that reconfigures (for example stereo then mono) does not
	// leave a populated element from the previous stream. Without this a
	// malformed mono stream carrying a CPE would decode into the retained slot
	// (the che != nil guard in decodeFrameGA would pass) and emit two channels
	// of stale audio instead of being rejected. The C frees elements absent
	// from the new layout in che_configure (aacdec.c av_freep(&ac->che...)).
	switch cfg.ChanConfig {
	case 1:
		d.che[TypeSCE][0] = reuseCPE(d.che[TypeSCE][0])
		d.che[TypeCPE][0] = nil
	case 2:
		d.che[TypeCPE][0] = reuseCPE(d.che[TypeCPE][0])
		d.che[TypeSCE][0] = nil
	default:
		return fmt.Errorf("%w: channel configuration %d", ErrUnsupported,
			cfg.ChanConfig)
	}
	d.cfg = cfg
	d.configured = true
	d.randomState = initRandomState
	return nil
}

// reuseCPE returns a zeroed channel element for the given slot, reusing the
// existing allocation when one is present so a pooled decoder that reconfigures
// (Reset for a new stream, ResetRaw) allocates nothing. A fresh decoder's slot
// is nil and gets one allocation, exactly as before; the differential gates are
// unaffected because a single stream configures its slot once.
func reuseCPE(che *CPE) *CPE {
	if che == nil {
		return &CPE{}
	}
	*che = CPE{}
	return che
}

// ResetADTS rearms the decoder for a fresh ADTS stream while keeping the
// allocated channel elements, the Elems backing array and the dsp IMDCT
// contexts, so a pooled caller (pcm.Decoder.Reset) re-decodes with zero
// allocation. The next frame's ADTS header reconfigures the layout via
// configure, which reuses the retained che allocation.
func (d *Decoder) ResetADTS() {
	d.adts = true
	d.configured = false
	d.cfg = Config{}
	d.Elems = d.Elems[:0]
}

// ResetRaw rearms the decoder for a fresh raw stream described by asc, reusing
// the retained allocations like ResetADTS. It configures immediately (raw has
// no per-frame header) so Config and Channels are valid before the first frame.
func (d *Decoder) ResetRaw(asc []byte) error {
	cfg, err := ParseASC(asc)
	if err != nil {
		return err
	}
	d.adts = false
	d.configured = false
	d.cfg = Config{}
	d.Elems = d.Elems[:0]
	return d.configure(cfg)
}
