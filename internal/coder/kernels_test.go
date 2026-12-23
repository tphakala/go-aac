// SPDX-License-Identifier: LGPL-2.1-or-later

//go:build !noasm

package coder

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/tphakala/go-aac/internal/fmath"
	"github.com/tphakala/go-aac/internal/tables"
	"github.com/tphakala/simd/cpu"
)

// TestKernelsAvailable asserts the availability flags bandCostKernelOK,
// nmrTrellisKernelOK and curveKernelOK are set wherever a kernel is compiled in
// and the CPU has it (AVX2 on amd64, with POPCNT for the band cost, NEON on
// arm64, never under SIMD_DISABLE). It checks the flags only.
// The RunsKernel tests check that each dispatch reaches its kernel: the kernels
// are bit-identical to the scalar loops, so every equivalence and golden test
// also passes when a dispatch condition is never true.
func TestKernelsAvailable(t *testing.T) {
	avx2 := runtime.GOARCH == "amd64" && cpu.X86.AVX2
	neon := runtime.GOARCH == "arm64" && cpu.ARM64.NEON
	if want := (avx2 && cpu.X86.POPCNT) || neon; bandCostKernelOK != want {
		t.Errorf("bandCostKernelOK = %v, want %v (GOARCH %s)", bandCostKernelOK, want, runtime.GOARCH)
	}
	if want := avx2 || neon; nmrTrellisKernelOK != want {
		t.Errorf("nmrTrellisKernelOK = %v, want %v (GOARCH %s)", nmrTrellisKernelOK, want, runtime.GOARCH)
	}
	if want := avx2 || neon; curveKernelOK != want {
		t.Errorf("curveKernelOK = %v, want %v (GOARCH %s)", curveKernelOK, want, runtime.GOARCH)
	}
}

// TestNMRTrellisFwdRunsKernel tells the kernel from the scalar loop by the
// entries past nCur: the kernels write whole vectors (see nmrTrellisFwdAsm), the
// scalar loop stops at nCur.
func TestNMRTrellisFwdRunsKernel(t *testing.T) {
	var st NMRState
	s := &st.trellis
	s.trans.reset(nmrStep)
	s.trans.setLambda(1)
	s.best[1][1] = nmrPoison
	nmrTrellisFwd(&s.dp[1], &s.best[1], &s.dp[0], &st.Nd[1], &st.Nb[1],
		s.trans.window(s.trans.windowStart(0)), 1, 1, 1)
	if ran := s.best[1][1] != nmrPoison; ran != nmrTrellisKernelOK {
		t.Fatalf("kernel ran = %v, want %v", ran, nmrTrellisKernelOK)
	}
}

// TestBandCostRunsKernel tells the kernel from the scalar loop by a code length
// table cut short: the loop checks its index against the length and panics, the
// kernel reads on, inside the full table.
func TestBandCostRunsKernel(t *testing.T) {
	full := tables.SpectralBits[EscBT-1]
	t.Cleanup(func() { tables.SpectralBits[EscBT-1] = full })
	tables.SpectralBits[EscBT-1] = full[:1]
	in := make([]float32, bandCostMinSize)
	for i := range in {
		in[i] = 10
	}
	var c Coder
	var ran bool
	func() {
		defer func() { ran = recover() == nil }()
		c.quantizeBandCost(in, nil, ScaleOnePos-ScaleDiv512, EscBT, 1, fmath.Inf32(), nil, nil)
	}()
	if ran != bandCostKernelOK {
		t.Fatalf("kernel ran = %v, want %v", ran, bandCostKernelOK)
	}
}

// TestNMRBandCurveRunsKernels tells the pair and quad kernels of the curves from
// the scalar loops by the lanes past the last candidate: for a block of one
// candidate a kernel still writes a whole vector of costs.
func TestNMRBandCurveRunsKernels(t *testing.T) {
	for name, magnitude := range map[string]float32{"pairs": 5, "quads": 1} {
		var c Coder
		sce := &SingleChannelElement{}
		sce.ICS.SwbSizes = []uint8{4}
		sce.ICS.GroupLen[0] = 1
		const sf = ScaleOnePos - ScaleDiv512 // quantizer step 1
		for i := range 4 {
			sce.Coeffs[i], c.scoefs[i] = magnitude, magnitude
		}
		c.curve.cost[1] = nmrPoison
		var nd [NMRNCand]float32
		var nb [NMRNCand]int32
		if n := c.nmrBandCurve(sce, 0, 0, 0, sf, nmrStep, 1, 1, magnitude, &nd, &nb); n != 1 {
			t.Fatalf("%s: %d candidates, want 1", name, n)
		}
		if ran := c.curve.cost[1] != nmrPoison; ran != curveKernelOK {
			t.Errorf("%s: kernel ran = %v, want %v", name, ran, curveKernelOK)
		}
	}
}

// TestAMD64VexOnly requires every instruction of the *_amd64.s files that names
// an XMM register to be VEX-encoded (a V mnemonic), as AGENTS.md rule 5 asks of
// amd64 kernels: the legacy-SSE form of a move such as MOVQ AX, X9 pays an
// AVX-SSE transition penalty when the caller leaves the upper YMM state dirty.
// Scalar integer instructions (POPCNTL included) name no XMM register and are
// not checked.
func TestAMD64VexOnly(t *testing.T) {
	files, err := filepath.Glob("*_amd64.s")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no *_amd64.s file found")
	}
	for _, file := range files {
		checkVexOnly(t, file)
	}
}

func checkVexOnly(t *testing.T, file string) {
	t.Helper()
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	xmm := regexp.MustCompile(`\bX(\d+|[A-Z])\b`) // XD and the like are macro parameters
	lineNo := 0
	for line := range strings.Lines(string(src)) {
		lineNo++
		if j := strings.Index(line, "//"); j >= 0 {
			line = line[:j]
		}
		if strings.HasPrefix(line, "#define") {
			continue
		}
		for ins := range strings.SplitSeq(line, ";") {
			fields := strings.Fields(ins)
			if len(fields) > 0 && strings.HasSuffix(fields[0], ":") {
				fields = fields[1:]
			}
			if len(fields) < 2 || !xmm.MatchString(ins) || strings.HasPrefix(fields[0], "V") {
				continue
			}
			if strings.Contains(fields[0], "(") { // a macro, whose own lines are checked
				continue
			}
			t.Errorf("%s:%d: non-VEX instruction on an XMM register: %s", file, lineNo, strings.TrimSpace(ins))
		}
	}
}
