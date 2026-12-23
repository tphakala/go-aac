// SPDX-License-Identifier: LGPL-2.1-or-later

package coder

import (
	"math/bits"
	"slices"

	"github.com/tphakala/go-aac/internal/fmath"
	"github.com/tphakala/go-aac/internal/tables"
)

const (
	nmrSfDiffs  = 2*ScaleMaxDiff + 1 // legal scalefactor differences, -60..60
	nmrTransPad = 2*NMRNCand - 1     // +Inf entries around every phase of the table
	nmrTransLen = nmrSfDiffs + nmrCoarse - 1 + (nmrCoarse+1)*nmrTransPad
)

// nmrTransWindow is one transition's view of the cost table: entry
// NMRNCand-1+(o-op) is the cost of moving from candidate op to candidate o. It
// covers every pair of candidates, with +Inf for a difference the bitstream
// cannot code.
type nmrTransWindow = [2*NMRNCand - 1]float32

// nmrTrellisScratch is the working memory of nmrSolve. Every solve writes the
// cells it reads, so its content never carries over.
type nmrTrellisScratch struct {
	dp    [128][NMRNCand]float32 // node cost plus best, per step and candidate
	best  [128][NMRNCand]float32 // cheapest way into the candidate
	trans nmrTransTable
}

// nmrTransTable holds the costs of all transitions of one solve. A transition
// between two bands moves the scalefactor by a fixed base plus (o-op)*step, so
// the costs it can use are every step-th one of the nmrSfDiffs legal ones: one
// of step phases of at most nq entries. The phases are stored one after another
// with nmrTransPad entries of +Inf between them and at both ends, so that every
// transition reads a contiguous window. Call reset, then setLambda, before
// window.
type nmrTransTable struct {
	cost   [nmrTransLen]float32
	step   int
	shift  int // log2(step)
	stride int // from one phase to the next, nq + nmrTransPad
}

// nmrInfTemplate is copied over the table to set its padding.
var nmrInfTemplate = slices.Repeat([]float32{fmath.Inf32()}, nmrTransLen)

// reset lays the table out for step, a power of two up to nmrCoarse, and sets
// the padding.
func (t *nmrTransTable) reset(step int) {
	t.step = step
	t.shift = bits.TrailingZeros(uint(step))
	t.stride = (nmrSfDiffs+step-1)>>t.shift + nmrTransPad
	copy(t.cost[:nmrTransPad+step*t.stride], nmrInfTemplate)
}

// setLambda fills the phases with the scalefactor costs at lam.
func (t *nmrTransTable) setLambda(lam float32) {
	for p := range t.step {
		row := t.cost[nmrTransPad+p*t.stride:][:t.stride-nmrTransPad]
		j := 0
		for i := p; i < nmrSfDiffs; i += t.step {
			row[j] = lam * float32(tables.ScalefactorBits[i])
			j++
		}
	}
}

// windowStart returns where the window of a transition begins, base being the
// first scalefactor of the band minus that of the previous one. A base too far
// out for any pair of candidates gets a window that holds only padding.
func (t *nmrTransTable) windowStart(base int) int {
	d := base + ScaleMaxDiff
	return (d&(t.step-1))*t.stride + clip(d>>t.shift+NMRNCand, 0, t.stride)
}

func (t *nmrTransTable) window(start int) *nmrTransWindow {
	return (*nmrTransWindow)(t.cost[start:])
}

// nmrTrellisFwd runs one forward step of the trellis, from the nPrev
// candidates of the previous band to the nCur candidates of this one:
//
//	best[o] = min(MaxFloat32, min over op < nPrev of prev[op] + tr[o-op])
//	dst[o]  = (nd[o] + lam*nb[o]) + best[o] if best[o] < MaxFloat32, else MaxFloat32
//
// with tr[o-op] standing for entry NMRNCand-1+(o-op) of the window. Mirrors
// aacencdsp.c:nmr_trellis_step_c @ d09d5afc3a in result, not in loop order: the
// +Inf entries replace its range test, and nmrTrellisPrev finds the
// back-pointer afterwards, for the one path that is read. Both counts must be
// in 1..NMRNCand, and no input that is read may be NaN or -Inf: -Inf plus a +Inf
// entry is a NaN, which the kernels keep and the scalar loop ignores.
//
// The entries of dst and best from nCur up are undefined afterwards, and
// prev[nPrev] may be overwritten (see nmrTrellisFwdAsm).
func nmrTrellisFwd(dst, best, prev, nd *[NMRNCand]float32, nb *[NMRNCand]int32,
	tr *nmrTransWindow, nCur, nPrev int, lam float32) {
	// The kernels check no bounds, so a count outside 1..NMRNCand panics here.
	_, _ = dst[nCur-1], prev[nPrev-1]
	if nmrTrellisKernelOK {
		nmrTrellisFwdAsm(&dst[0], &best[0], &prev[0], &nd[0], &nb[0], &tr[NMRNCand-1], nCur, nPrev, lam)
		return
	}
	nmrTrellisFwdScalar(dst, best, prev, nd, nb, tr, nCur, nPrev, lam)
}

// nmrTrellisFwdScalar is the reference form of the step. The conversion around
// the product keeps the multiply and the add separately rounded; without it
// the compiler may fuse them.
func nmrTrellisFwdScalar(dst, best, prev, nd *[NMRNCand]float32, nb *[NMRNCand]int32,
	tr *nmrTransWindow, nCur, nPrev int, lam float32) {
	p := prev[:nPrev]
	for o := range nCur {
		m := float32(fmath.MaxFloat32)
		w := tr[NMRNCand+o-nPrev:][:nPrev] // op rises as the entry falls
		j := len(w) - 1
		for _, v := range p {
			if c := v + w[j]; c < m {
				m = c
			}
			j--
		}
		best[o] = m
		if m < fmath.MaxFloat32 {
			node := nd[o] + float32(lam*float32(nb[o]))
			dst[o] = node + m
		} else {
			dst[o] = fmath.MaxFloat32
		}
	}
}

// nmrTrellisPrev returns the back-pointer of candidate o: the lowest op whose
// cost equals m, the minimum the forward step stored in best[o], or 0 when no
// candidate reaches o. The lowest op is the one the C keeps on a tie. The scan
// covers the whole row because a fixed length needs no bounds checks; it stops
// before the undefined entries, since m is the cost of one of the candidates.
func nmrTrellisPrev(prev *[NMRNCand]float32, m float32, tr *nmrTransWindow, o int) int {
	if m < fmath.MaxFloat32 {
		w := (*[NMRNCand]float32)(tr[o:])
		for op := range prev {
			if prev[op]+w[NMRNCand-1-op] == m {
				return op
			}
		}
	}
	return 0
}
