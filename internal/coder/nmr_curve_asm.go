// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm && (amd64 || arm64)

package coder

// curvePairsAsm costs one window of a band for lanes candidates at once: AVX2 in
// nmr_curve_amd64.s, eight per block, and NEON in nmr_curve_arm64.s, four per
// block. Lane o has parameters q34[o], iq[o], qs[o] and the pair book of
// slot[o], and gets the cost and the bits curvePairsScalar returns for them, bit
// for bit: each lane adds its terms in coefficient order, each rounded
// separately. TestNMRBandCurveShapes, TestNMRBandCurveBoundaries and
// FuzzNMRBandCurveEquiv gate it.
//
// in and scaled address n coefficients, n a multiple of 4 and at most curveMax.
// lanes is at least 1. The kernels work on whole blocks:
//   - q34, iq, qs and slot are read, and cost and bits written, up to lanes
//     rounded up to 8 (amd64) or 4 (arm64). curvePad keeps this inside the arrays.
//   - The results of the extra lanes are discarded, but their slot has to keep
//     the code length lookup inside the table. Slot 1 does: they quantize to at
//     most 16 here and at most 2 in curveQuadsAsm. Slot 0 does not.
//
//go:noescape
func curvePairsAsm(in, scaled, q34, iq, qs *float32, slot *int32, pow43 *[8192]float32, n int, cost *float32, bits *int32, lanes int)

// curveQuadsAsm is curvePairsAsm for the quad books, against curveQuadsScalar.
// Its lanes may start at any candidate.
//
//go:noescape
func curveQuadsAsm(in, scaled, q34, iq *float32, slot *int32, n int, cost *float32, bits *int32, lanes int)
