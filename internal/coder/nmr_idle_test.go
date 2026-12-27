// SPDX-License-Identifier: LGPL-2.1-or-later

package coder

import (
	"math"
	"math/rand"
	"testing"

	"github.com/tphakala/go-aac/internal/tables"
)

// TestNMRIdleMatchesSearch compares NMRIdle with what the search codes, on bands
// around their thresholds. In a long frame both agree. In a short one the search
// lowers thresholds first, so NMRIdle may only miss an idle channel.
func TestNMRIdleMatchesSearch(t *testing.T) {
	const rate, bandwidth = 48000, 16000
	rng := rand.New(rand.NewSource(1))
	var c Coder
	const frames = 600
	var idles [2]int // long, short
	for i := range frames {
		var st NMRState
		var sce SingleChannelElement
		var psy [128]PsyBand
		ics := &sce.ICS
		short := i % 2
		ics.NumWindows, ics.NumSwb, ics.SwbSizes = 1, int(tables.NumSwb1024[3]), tables.SwbSize1024[3]
		ics.GroupLen[0] = 1
		if short == 1 {
			ics.WindowSequence[0] = EightShortSequence
			ics.NumWindows, ics.NumSwb, ics.SwbSizes = 8, int(tables.NumSwb128[3]), tables.SwbSize128[3]
			for w := 0; w < 8; w += 2 {
				ics.GroupLen[w] = 2
			}
		}
		level := []float64{0.09, 0.3, 0.99, 1.02}[rng.Intn(4)]
		for w := range ics.NumWindows {
			level := level
			if w > 0 && rng.Intn(16) == 0 {
				level = 1.02 // a single window, not always the first of its group
			}
			start := 0
			for g := range ics.NumSwb {
				size := int(ics.SwbSizes[g])
				thr := math.Pow(10, 4*rng.Float64())
				ener := thr * level * rng.Float64()
				if start*rate*ics.NumWindows >= bandwidth*2048 {
					ener = 2 * thr // above the cutoff nothing is coded
				}
				psy[w*16+g] = PsyBand{Threshold: float32(thr), Energy: float32(ener), Spread: 0.5}
				for k := range size {
					sce.Coeffs[w*128+start+k] = float32(math.Sqrt(ener / float64(size)))
				}
				start += size
			}
		}
		idle := NMRIdle(&sce, &psy, bandwidth, rate)
		in := &NMRInput{BitRate: 128000, SampleRate: rate, Channels: 2, FrameNum: 1, BitresAlloc: -1,
			Bandwidth: bandwidth, RateControlOK: true, QScaleChannels: 2}
		c.SearchForQuantizersNMR(in, &st, &sce, &psy, 120)
		coded := st.Counted[0] > 0
		if idle && coded || short == 0 && idle == coded {
			t.Fatalf("frame %d, short %d: idle %v, coded %v", i, short, idle, coded)
		}
		if idle {
			idles[short]++
		}
	}
	for short, n := range idles {
		if n < 20 || n > frames/2-20 {
			t.Errorf("short %d: %d of %d frames idle, too few of one kind to compare", short, n, frames/2)
		}
	}
}
