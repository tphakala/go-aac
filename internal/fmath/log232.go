// SPDX-License-Identifier: BSD-3-Clause
// Copyright 2009 The Go Authors. All rights reserved.
//
// Derived from Go 1.27.0 GOROOT/src/math/log.go, like portable_log.go, whose
// log and log2 stay the reference this file is tested against. See
// PROVENANCE.md ("Go standard library derivations").

package fmath

import "math"

// Log232 is float32 base-2 logarithm, replacing C log2f. It returns
// float32(log2(float64(x))) for every x, but takes the fraction and exponent of
// a normal float32 straight from its bits instead of through Frexp and the
// special cases of log.
func Log232(x float32) float32 {
	b := math.Float32bits(x)
	if b-0x00800000 >= 0x7f000000 {
		return float32(log2(float64(x))) // zero, subnormal, negative, Inf, NaN
	}
	e := int32(b>>23) - 126
	lg := float64(logFrac(b&0x007fffff|0x3f000000) * (1 / math.Ln2)) // no cross-statement FMA
	return float32(lg + float64(e))
}

// logFrac returns log(f) for the float32 f in [0.5, 1) with the bits fb. It
// evaluates log's reduction and polynomial with the same constants, operation
// order and rounding barriers.
func logFrac(fb uint32) float64 {
	const (
		Ln2Hi = 6.93147180369123816490e-01 /* 3fe62e42 fee00000 */
		Ln2Lo = 1.90821492927058770002e-10 /* 3dea39ef 35793c76 */
		L1    = 6.666666666666735130e-01   /* 3FE55555 55555593 */
		L2    = 3.999999999940941908e-01   /* 3FD99999 9997FA04 */
		L3    = 2.857142874366239149e-01   /* 3FD24924 94229359 */
		L4    = 2.222219843214978396e-01   /* 3FCC71C5 1D8E78AF */
		L5    = 1.818357216161805012e-01   /* 3FC74664 96CB03DE */
		L6    = 1.531383769920937332e-01   /* 3FC39A09 D078C69F */
		L7    = 1.479819860511658591e-01   /* 3FC2F112 DF3E5244 */
	)

	// reduce: 0x3f3504f3 is the largest float32 below Sqrt2/2; double the
	// fraction at or below it by raising its exponent.
	low := (fb - 0x3f3504f4) >> 31
	f := float64(math.Float32frombits(fb+low<<23)) - 1
	k := -float64(int32(low))

	s := f / (2 + f)
	s2 := s * s
	s4 := s2 * s2
	t1 := float64(s4*L7) + L5
	t1 = float64(s4*t1) + L3
	t1 = float64(s4*t1) + L1
	t1 = float64(s2 * t1)
	t2 := float64(s4*L6) + L4
	t2 = float64(s4*t2) + L2
	t2 = float64(s4 * t2)
	R := t1 + t2
	hfsq := float64(0.5 * f * f)
	p := float64(s*(hfsq+R)) + float64(k*Ln2Lo)
	q := hfsq - p
	d := q - f
	return float64(k*Ln2Hi) - d
}
