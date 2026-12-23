// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build noasm || !(amd64 || arm64)

package coder

const curveKernelOK = false

func curvePairsAsm(in, scaled, q34, iq, qs *float32, slot *int32, pow43 *[8192]float32, n int, cost *float32, bits *int32, lanes int) {
	panic("go-aac: curve kernel not compiled in")
}

func curveQuadsAsm(in, scaled, q34, iq *float32, slot *int32, n int, cost *float32, bits *int32, lanes int) {
	panic("go-aac: curve kernel not compiled in")
}
