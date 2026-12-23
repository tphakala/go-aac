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

	"github.com/tphakala/simd/cpu"
)

// TestKernelsAvailable asserts the availability flags bandCostKernelOK and
// nmrTrellisKernelOK are set wherever a kernel is compiled in and the CPU has it
// (AVX2 on amd64, with POPCNT for the band cost, NEON on arm64, never under
// SIMD_DISABLE). It checks the flags only. TestNMRTrellisFwdRunsKernel checks
// that nmrTrellisFwd reaches its kernel; nothing observes that for
// quantizeAndEncodeBandCost: the kernels are bit-identical to the scalar loops,
// so every equivalence and golden test also passes when a dispatch condition is
// never true.
func TestKernelsAvailable(t *testing.T) {
	avx2 := runtime.GOARCH == "amd64" && cpu.X86.AVX2
	neon := runtime.GOARCH == "arm64" && cpu.ARM64.NEON
	if want := (avx2 && cpu.X86.POPCNT) || neon; bandCostKernelOK != want {
		t.Errorf("bandCostKernelOK = %v, want %v (GOARCH %s)", bandCostKernelOK, want, runtime.GOARCH)
	}
	if want := avx2 || neon; nmrTrellisKernelOK != want {
		t.Errorf("nmrTrellisKernelOK = %v, want %v (GOARCH %s)", nmrTrellisKernelOK, want, runtime.GOARCH)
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
	xmm := regexp.MustCompile(`\bX\d+\b`)
	lineNo := 0
	for line := range strings.Lines(string(src)) {
		lineNo++
		if j := strings.Index(line, "//"); j >= 0 {
			line = line[:j]
		}
		for ins := range strings.SplitSeq(line, ";") {
			fields := strings.Fields(ins)
			if len(fields) > 0 && strings.HasSuffix(fields[0], ":") {
				fields = fields[1:]
			}
			if len(fields) < 2 || !xmm.MatchString(ins) || strings.HasPrefix(fields[0], "V") {
				continue
			}
			t.Errorf("%s:%d: non-VEX instruction on an XMM register: %s", file, lineNo, strings.TrimSpace(ins))
		}
	}
}
