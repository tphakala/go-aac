// SPDX-License-Identifier: LGPL-2.1-or-later
package coder

import (
	"math"
	"math/rand"
	"testing"

	"github.com/tphakala/go-aac/internal/fmath"
	"github.com/tphakala/go-aac/internal/tables"
)

// nmrTrellisStepRef is nmr_trellis_step_c @ d09d5afc3a transcribed statement for statement.
func nmrTrellisStepRef(dp []float32, bp []uint8, dpp, node, lamsf []float32,
	nCur, nPrev, base, step, mdiff int) {
	for o := range nCur {
		best := -1
		bestc := float32(fmath.MaxFloat32)
		for op := range nPrev {
			d := base + (o-op)*step
			if d < -mdiff || d > mdiff {
				continue
			}
			c := dpp[op] + lamsf[d+mdiff]
			if c < bestc {
				bestc = c
				best = op
			}
		}
		if best < 0 {
			bp[o] = 0
			dp[o] = fmath.MaxFloat32
		} else {
			bp[o] = uint8(best)
			dp[o] = node[o] + bestc
		}
	}
}

// nmrSolveRef is nmr_solve @ d09d5afc3a on the reference step; it also returns the last iteration's costs.
func nmrSolveRef(st *NMRState, blo, bnc []int, step int, act []int, nact, destbits int,
	chosen []int, loL, hiL float32, iters int) (lam float32, dp [][]float32) {
	lam = 1
	dp = make([][]float32, nact)
	bp := make([][]uint8, nact)
	for k := range nact {
		dp[k], bp[k] = make([]float32, bnc[act[k]]), make([]uint8, bnc[act[k]])
	}
	node := make([]float32, NMRNCand)
	lamsf := make([]float32, 2*ScaleMaxDiff+1)
	for it := range iters {
		lam = fmath.Sqrt32(loL * hiL)
		for i := range lamsf {
			lamsf[i] = lam * float32(tables.ScalefactorBits[i])
		}
		for k := range nact {
			b := act[k]
			for o := range bnc[b] {
				node[o] = st.Nd[b][o] + float32(lam*float32(st.Nb[b][o]))
			}
			if k == 0 {
				copy(dp[0], node)
				continue
			}
			pb := act[k-1]
			nmrTrellisStepRef(dp[k], bp[k], dp[k-1], node, lamsf, bnc[b], bnc[pb], blo[b]-blo[pb], step, ScaleMaxDiff)
		}
		beo, bec := 0, float32(fmath.MaxFloat32)
		for o, v := range dp[nact-1] {
			if v < bec {
				bec, beo = v, o
			}
		}
		chosen[act[nact-1]] = beo
		for k := nact - 1; k > 0; k-- {
			chosen[act[k-1]] = int(bp[k][chosen[act[k]]])
		}
		total := 0
		for k := range nact {
			b := act[k]
			total += int(st.Nb[b][chosen[b]])
			if k > 0 {
				pb := act[k-1]
				total += scalefactorBits((blo[b] + chosen[b]*step) - (blo[pb] + chosen[pb]*step))
			}
		}
		if it == iters-1 {
			break
		}
		if total > destbits {
			loL = lam
		} else {
			hiL = lam
		}
	}
	return lam, dp
}

const nmrPoison = -1e30 // wins every minimum it is read into

// checkNMRSolve requires nmrSolve to match the C-shaped reference bit for bit.
func checkNMRSolve(t *testing.T, st *NMRState, blo, bnc []int, step int, act []int, destbits int, loL, hiL float32, iters int) {
	t.Helper()
	nact := len(act)
	for _, b := range act {
		for o := bnc[b]; o < NMRNCand; o++ {
			st.Nd[b][o], st.Nb[b][o] = nmrPoison, 0
		}
	}
	for k := range min(nact+1, 128) {
		for o := range st.trellis.dp[k] {
			st.trellis.dp[k][o] = nmrPoison
		}
	}
	for i := range st.trellis.trans.cost {
		st.trellis.trans.cost[i] = nmrPoison
	}
	var got, want [128]int
	var c *Coder // nmrSolve does not touch its receiver
	wantLam, dp := nmrSolveRef(st, blo, bnc, step, act, nact, destbits, want[:], loL, hiL, iters)
	gotLam := c.nmrSolve(st, blo, bnc, step, act, nact, destbits, got[:], loL, hiL, iters)
	if math.Float32bits(gotLam) != math.Float32bits(wantLam) {
		t.Fatalf("lam = %v, want %v", gotLam, wantLam)
	}
	for k, row := range dp {
		for o, v := range row {
			if g := st.trellis.dp[k][o]; math.Float32bits(g) != math.Float32bits(v) {
				t.Fatalf("step %d: dp[%d][%d] = %v, want %v (blo %v bnc %v act %v)", step, k, o, g, v, blo, bnc, act)
			}
		}
	}
	if got != want {
		t.Fatalf("step %d: chosen %v, want %v (blo %v bnc %v act %v)", step, got[:], want[:], blo, bnc, act)
	}
	if nact < 128 {
		for o, v := range st.trellis.dp[nact] {
			if v != nmrPoison {
				t.Fatalf("step %d: solve wrote dp[%d][%d], past its last row (bnc %v)", step, nact, o, bnc)
			}
		}
	}
}

// fillCurves draws the cost curves of the bands in act. ties draws small
// multiples of 0.5 with +Inf and MaxFloat32 entries, so exact ties and dead
// states are common. Otherwise distortion rises and bits fall with o, as in a
// real curve, so the lambda search moves; one bit count in 16 is above 2^24,
// where float32(nb) rounds. NaN is not drawn.
func fillCurves(st *NMRState, bnc, act []int, ties bool, rng *rand.Rand) {
	for _, b := range act {
		for o := range bnc[b] {
			if !ties {
				st.Nd[b][o] = 2*(float32(o)+rng.Float32()) - 0.5
				st.Nb[b][o] = int32(20*(bnc[b]-o) + rng.Intn(20))
				if rng.Intn(16) == 0 {
					st.Nb[b][o] = 1<<24 + 1 + 2*int32(rng.Intn(8))
				}
				continue
			}
			st.Nd[b][o] = 0.5 * float32(rng.Intn(4))
			st.Nb[b][o] = int32(rng.Intn(3))
			switch rng.Intn(12) {
			case 0:
				st.Nd[b][o] = fmath.Inf32()
			case 1:
				st.Nd[b][o] = fmath.MaxFloat32
			}
		}
	}
}

// TestNMRSolveTransitions runs two-band solves over every pair from a list of
// candidate counts, at base offsets on and next to every edge of the
// +/-ScaleMaxDiff window. The list holds the counts next to the block boundaries
// of both kernels up to 33, and the two largest; FuzzNMRSolveEquiv has a seed
// that runs every count.
func TestNMRSolveTransitions(t *testing.T) {
	rng := rand.New(rand.NewSource(139))
	var st NMRState
	act := []int{0, 1}
	ns := []int{1, 2, 4, 5, 8, 9, 12, 13, 16, 17, 20, 21, 24, 25, 28, 29, 32, 33, 95, 96}
	for _, step := range []int{nmrStep, nmrCoarse} {
		for _, nPrev := range ns {
			for _, nCur := range ns {
				// The largest and smallest offsets that leave one pair reachable.
				up, down := ScaleMaxDiff+step*(nPrev-1), -ScaleMaxDiff-step*(nCur-1)
				for _, base := range []int{0, 5, -5, 60, 61, -60, -61, up, up + 1, down, down - 1, 255, -255} {
					for _, lam := range []float32{0, 0.5, 0.37} {
						bnc := []int{nPrev, nCur}
						fillCurves(&st, bnc, act, lam != 0.37, rng)
						checkNMRSolve(t, &st, []int{0, base}, bnc, step, act, 0, lam, lam, 1)
					}
				}
			}
		}
	}
}

// TestNMRTrellisFwdRejectsCounts requires a panic for a candidate count of 0 or
// above NMRNCand, on either side. The kernels do not check the counts: at
// nPrev 0 the amd64 loop runs off the row.
func TestNMRTrellisFwdRejectsCounts(t *testing.T) {
	var st NMRState
	s := &st.trellis
	s.trans.reset(nmrStep)
	for _, n := range []struct{ cur, prev int }{{0, 1}, {NMRNCand + 1, 1}, {1, 0}, {1, NMRNCand + 1}} {
		panicked := func() (p bool) {
			defer func() { p = recover() != nil }()
			nmrTrellisFwd(&s.dp[1], &s.best[1], &s.dp[0], &st.Nd[1], &st.Nb[1],
				s.trans.window(s.trans.windowStart(0)), n.cur, n.prev, 1)
			return false
		}()
		if !panicked {
			t.Fatalf("nCur %d, nPrev %d: no panic", n.cur, n.prev)
		}
	}
}

// FuzzNMRSolveEquiv runs whole solves: up to 128 bands, two bytes each
// (candidate count and first scalefactor), some skipped as PNS bands are.
func FuzzNMRSolveEquiv(f *testing.F) {
	bands := func(n int, at func(k int) (count, lo int)) []byte {
		b := make([]byte, 0, 2*n)
		for k := range n {
			count, lo := at(k)
			b = append(b, byte(count-1), byte(lo))
		}
		return b
	}
	fine := func(k int) (count, lo int) { return 14 + k%4, 100 + k*7%23 }
	f.Add(bands(49, fine), false, false, false, float32(0.1), 6000, uint8(9), int64(1))
	f.Add(bands(49, fine), false, true, true, float32(0.5), 85, uint8(14), int64(2))                                                            // PNS bands skipped, ties
	f.Add(bands(112, func(k int) (count, lo int) { return 8 + k%4, 90 + k*11%31 }), true, false, true, float32(0.1), 6126, uint8(13), int64(3)) // iteration 6 costs exactly the budget
	f.Add(bands(128, func(k int) (count, lo int) { return 1 + k*37%96, k * 53 % 256 }), true, true, false, float32(0.5), 400, uint8(3), int64(4))
	f.Add(bands(3, func(k int) (count, lo int) { return 1, k * 100 }), false, true, false, float32(1), 0, uint8(1), int64(5)) // no reachable state
	f.Add(bands(1, fine), false, false, false, float32(1), 100, uint8(4), int64(6))
	f.Fuzz(func(t *testing.T, bands []byte, coarse, ties, skip bool, lam float32, destbits int, itersR uint8, seed int64) {
		if !(lam >= 0 && lam <= 1e30) {
			t.Skip("lambda is always finite and non-negative")
		}
		n := min(len(bands)/2, 128)
		rng := rand.New(rand.NewSource(seed))
		var act []int
		blo, bnc := make([]int, n), make([]int, n)
		for b := range n {
			bnc[b], blo[b] = 1+int(bands[2*b])%NMRNCand, int(bands[2*b+1])
			if !skip || b == 0 || rng.Intn(4) != 0 {
				act = append(act, b)
			}
		}
		if len(act) == 0 {
			t.Skip("no bands")
		}
		step := nmrStep
		if coarse {
			step = nmrCoarse
		}
		var st NMRState
		fillCurves(&st, bnc, act, ties, rng)
		checkNMRSolve(t, &st, blo, bnc, step, act, destbits, lam/32, lam*32, 1+int(itersR)%nmrIters)
	})
}

// BenchmarkNMRSolve times one lambda iteration at the two real shapes: the
// coarse grid (step 8, about 11 candidates) and the fine one (step 1, 17).
func BenchmarkNMRSolve(b *testing.B) {
	for _, bm := range []struct {
		name        string
		cands, step int
	}{{"coarse_11", 11, nmrCoarse}, {"fine_17", 17, nmrStep}} {
		b.Run(bm.name, func(b *testing.B) {
			var st NMRState
			var c *Coder
			var blo, bnc, act, chosen [49]int
			for k := range act {
				act[k], bnc[k], blo[k] = k, bm.cands, 100+k*7%23
			}
			fillCurves(&st, bnc[:], act[:], false, rand.New(rand.NewSource(1)))
			for b.Loop() {
				c.nmrSolve(&st, blo[:], bnc[:], bm.step, act[:], len(act), 6000, chosen[:], 0.1, 0.1, 1)
			}
		})
	}
}
