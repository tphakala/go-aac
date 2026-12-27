// SPDX-License-Identifier: LGPL-2.1-or-later

package enc

import (
	"testing"

	"github.com/tphakala/go-aac/internal/coder"
	"github.com/tphakala/go-aac/internal/fmath"
	"github.com/tphakala/go-aac/internal/tables"
)

// TestNMRDecideStereoDecoderLimits pins which bands stay L/R because a decoder
// could not rebuild them from intensity stereo, or because mid/side does not pay
// above the intensity rate. Every band here passes the image test. Levels are rms in
// the integer units a fixed-point decoder holds the carrier in, 1/8 of an encoder
// coefficient.
func TestNMRDecideStereoDecoderLimits(t *testing.T) {
	const (
		over90  = 1 << 16 // 96.3 dB, position 64 from equal levels
		under90 = 1 << 14 // 84.3 dB, position 56
	)
	for _, tc := range []struct {
		name    string
		bitRate int
		groups  []int        // window groups of a short block with one band each, nil for a long block
		lr      [][2]float32 // left and right level of consecutive bands
		want    string       // I intensity, M mid/side, - L/R
	}{
		{"normal levels", 96000, nil, [][2]float32{{100, 200}, {200, 100}, {4, 4 * under90}}, "III"},
		{"carrier level", 96000, nil, [][2]float32{{1.9, 1000}, {2.1, 1000}}, "-I"},
		{"first band out of reach", 96000, nil, [][2]float32{{4, 4 * over90}, {4, 4 * under90}, {4, 4 * over90}}, "-II"},
		{"step down", 96000, nil, [][2]float32{{1e5, 50}, {50, 1e5}, {100, 200}}, "I-I"},
		{"step up", 96000, nil, [][2]float32{{50, 1e5}, {1e5, 50}, {100, 200}}, "I-I"},
		// M/S pays up to a level ratio of 1+sqrt(2), 2.4142, when the channels are alike.
		{"above the intensity rate", 200000, nil, [][2]float32{{100, 241}, {100, 242}, {241, 100}, {242, 100}, {100, -241}}, "M-M-M"},
		{"both channels quiet", 96000, nil, [][2]float32{{0.1, 60}, {60, 0.1}}, "II"},
		// The quiet pair is at -77 and takes -60. The loud one, at -125, is within
		// reach of -77 but not of -60.
		{"quiet pair out of reach", 96000, nil, [][2]float32{{1e-4, 60}, {4, 1e10}}, "I-"},
		{"quiet pair out of reach, right too quiet", 96000, nil, [][2]float32{{60, 1e-4}}, "I"},
		// The third pair is at -4 but could only take -57, 80 dB too loud.
		{"quiet pair that would get loud", 96000, nil, [][2]float32{{1e-7, 60}, {1e-7, 60}, {30, 60}}, "II-"},
		{"carrier level in a window group", 96000, []int{8}, [][2]float32{{1.9, 1000}}, "-"},
		{"carrier level in window groups", 96000, []int{3, 5}, [][2]float32{{2.1, 1000}, {1.9, 1000}}, "I-"},
		{"step between window groups", 96000, []int{4, 4}, [][2]float32{{50, 1e5}, {1e5, 50}}, "I-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cpe, psy := limitsTestPair(tc.groups, tc.lr)
			nmrDecideStereo(stereoInput{
				sampleRate: 48000, bitRate: tc.bitRate, channels: 2,
				midSide: -1, intensityStereo: true, haveNMR: true,
			}, cpe, &psy[0], &psy[1])

			got := make([]byte, len(tc.lr))
			for i := range got {
				switch g, _, _, _ := limitsTestBand(cpe, tc.groups, i); {
				case cpe.IsMask[g]:
					got[i] = 'I'
				case cpe.MsMask[g]:
					got[i] = 'M'
				default:
					got[i] = '-'
				}
			}
			if string(got) != tc.want {
				t.Fatalf("bands coded %s, want %s", got, tc.want)
			}
			// The writer must not have to clamp the position of a loud band.
			coder.SetSpecialBandScalefactors(&cpe.Ch[1])
			for i, lv := range tc.lr {
				if g, _, _, _ := limitsTestBand(cpe, tc.groups, i); cpe.IsMask[g] && max(lv[0], lv[1]) >= 64 {
					if sf, pos := cpe.Ch[1].SfIdx[g], coder.IntensityPosition(cpe.Ch[1].IsEner[g]); sf != pos {
						t.Errorf("band %d written at position %d, want %d", i, sf, pos)
					}
				}
			}
		})
	}
}

// TestNMRMSPaysUnlikeChannels pins that equal levels alone do not make M/S pay.
func TestNMRMSPaysUnlikeChannels(t *testing.T) {
	if nmrMSPays(100, 100, 0) {
		t.Error("M/S pays for two channels with nothing in common")
	}
}

// limitsTestBand returns the index and the first window of band i, and its lines.
func limitsTestBand(cpe *coder.ChannelElement, groups []int, i int) (idx, w, from, to int) {
	ics := &cpe.Ch[0].ICS
	if groups == nil {
		g := 27 + i // the first band above nmrISLowLimit at 48 kHz is 27
		return g, 0, int(ics.SwbOffset[g]), int(ics.SwbOffset[g+1])
	}
	for _, n := range groups[:i] {
		w += n
	}
	return w*16 + 7, w, int(ics.SwbOffset[7]), int(ics.SwbOffset[8]) // and 7 in a short window
}

// limitsTestPair returns a channel pair with the given levels in consecutive bands,
// and thresholds that leave them to the image test.
func limitsTestPair(groups []int, lr [][2]float32) (*coder.ChannelElement, *[2][128]coder.PsyBand) {
	cpe, psy := new(coder.ChannelElement), new([2][128]coder.PsyBand)
	for ch := range cpe.Ch {
		ics := &cpe.Ch[ch].ICS
		ics.NumWindows = 1
		ics.GroupLen[0] = 1
		ics.SwbSizes = tables.SwbSize1024[3]
		ics.SwbOffset = tables.SwbOffset1024[3]
		ics.NumSwb = int(tables.NumSwb1024[3])
		if groups != nil {
			ics.NumWindows = 8
			ics.SwbSizes = tables.SwbSize128[3]
			ics.SwbOffset = tables.SwbOffset128[3]
			ics.NumSwb = int(tables.NumSwb128[3])
		}
		for g := range psy[ch] {
			psy[ch][g].Threshold = fmath.MaxFloat32 / 16
		}
	}
	for i, lv := range lr {
		_, w, from, to := limitsTestBand(cpe, groups, i)
		n := 1
		if groups != nil {
			n = groups[i]
		}
		for ch := range cpe.Ch {
			cpe.Ch[ch].ICS.GroupLen[w] = n
			for w2 := range n {
				for k := from; k < to; k++ {
					cpe.Ch[ch].Coeffs[(w+w2)*128+k] = lv[ch] / 8
				}
			}
		}
	}
	return cpe, psy
}
