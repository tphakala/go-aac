// SPDX-License-Identifier: LGPL-2.1-or-later

package aac

import "github.com/tphakala/go-aac/internal/simdbuild"

// SIMDEnabled reports whether this build has the SIMD kernels compiled in instead of
// their scalar counterparts; doc/performance.md lists them. They are the default; a
// build with -tags noasm links the scalar kernels and no SIMD code, and
// SIMDEnabled returns false.
//
// It is a performance signal and nothing more. The opt-out exists for a
// consumer who wants a pure-Go binary with no linked assembly; SIMDEnabled lets
// a build or startup check assert which one it got. It says nothing about
// output: both builds produce byte-identical streams and samples and pass the same
// differential gate against the C reference. It also says nothing about the CPU
// underneath: each kernel takes the widest path its host offers and falls back to
// scalar code.
func SIMDEnabled() bool { return simdbuild.Enabled }
