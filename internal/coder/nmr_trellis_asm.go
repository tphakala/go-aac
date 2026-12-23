// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm && (amd64 || arm64)

package coder

// nmrTrellisFwdAsm is nmrTrellisFwd on whole vectors: AVX2 in
// nmr_trellis_amd64.s, NEON in nmr_trellis_arm64.s. Each product and sum is
// rounded separately, in the order of nmrTrellisFwdScalar, so the results match
// it bit for bit. TestNMRSolveTransitions and FuzzNMRSolveEquiv gate it.
//
// Every row pointer addresses NMRNCand entries. tr points at the entry for
// o-op = 0, with NMRNCand-1 entries on either side. Both counts are in
// 1..NMRNCand. The kernels reach past them, but never past a row:
//   - nd and nb are read, and dst and best written, over nCur rounded up to
//     whole vectors: a multiple of 4 on arm64; on amd64 blocks of 32, then 16,
//     24 or 32 for the rest.
//   - amd64 takes prev in pairs. When nPrev is odd it first stores +Inf in
//     prev[nPrev], which never wins the minimum.
//
//go:noescape
func nmrTrellisFwdAsm(dst, best, prev, nd *float32, nb *int32, tr *float32, nCur, nPrev int, lam float32)
