// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm

package tx

import "github.com/tphakala/simd/cpu"

// imdctKernelOK reports whether the inverse MDCT kernels run on this CPU: they
// need NEON, and the cpu package already reflects SIMD_DISABLE when this package
// initializes. When false, every stage runs its scalar loop.
var imdctKernelOK = cpu.ARM64.NEON
