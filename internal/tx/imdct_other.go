// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build noasm || !(amd64 || arm64)

package tx

// Without inverse MDCT kernels (-tags noasm, or an architecture that has none)
// every stage runs its scalar loop; the constant lets the compiler drop the kernel
// branches, so the functions below are never called.
const imdctKernelOK = false

const noKernel = "go-aac: inverse MDCT kernels not compiled in"

func srCombineAsm(z *complex32, cos *int32, n int) { panic(noKernel) }

func fft8Asm(z *complex32, cos *int32) { panic(noKernel) }

func fft16Asm(z *complex32, cos *int32) { panic(noKernel) }

func imdctPreAsm(z *complex32, src, m *int32, exp *complex32, half int) { panic(noKernel) }

func imdctPostAsm(dst *int32, z, exp *complex32, quarter int) { panic(noKernel) }
