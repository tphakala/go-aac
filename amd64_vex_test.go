// SPDX-License-Identifier: LGPL-2.1-or-later

package aac

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestAMD64VexOnly requires every instruction of the module's *_amd64.s files that names
// an XMM register to be VEX-encoded (a V mnemonic), as AGENTS.md rule 5 asks of
// amd64 kernels: the legacy-SSE form of a move such as MOVQ AX, X9 pays an
// AVX-SSE transition penalty when the caller leaves the upper YMM state dirty.
// Scalar integer instructions (POPCNTL included) name no XMM register and are
// not checked.
func TestAMD64VexOnly(t *testing.T) {
	files, err := filepath.Glob("internal/*/*_amd64.s")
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
