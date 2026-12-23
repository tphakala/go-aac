// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build noasm || !(amd64 || arm64)

package coder

// Without a trellis kernel (-tags noasm, or an architecture that has none)
// nmrTrellisFwd always runs its scalar loop; the constant lets the compiler
// drop the kernel branch.
const nmrTrellisKernelOK = false

// nmrTrellisFwdAsm is never called: nmrTrellisKernelOK is false.
func nmrTrellisFwdAsm(dst, best, prev, nd *float32, nb *int32, tr *float32, nCur, nPrev int, lam float32) {
	panic("go-aac: NMR trellis kernel not compiled in")
}
