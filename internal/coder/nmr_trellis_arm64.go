// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm

package coder

import "github.com/tphakala/simd/cpu"

// nmrTrellisKernelOK reports whether nmrTrellisFwdAsm runs on this CPU: it needs
// NEON, and the cpu package already reflects SIMD_DISABLE when this package
// initializes. When false, nmrTrellisFwd runs the scalar loop.
var nmrTrellisKernelOK = cpu.ARM64.NEON
