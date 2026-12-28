// SPDX-License-Identifier: LGPL-2.1-or-later

package aac

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/tphakala/simd/asmcheck"
)

// TestAsmDispatch checks that every assembly kernel under internal runs only
// behind a test of the CPU features its instructions need, and that something
// calls it. No other test sees a mistake there: a kernel gives the same bits as
// the scalar loop, and a missing feature test faults only on a CPU without the
// feature. The check reads the source, so it covers both architectures on any host.
func TestAsmDispatch(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		files, err := filepath.Glob("internal/*/*_" + arch + ".s")
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Fatalf("no *_%s.s file found", arch)
		}
		for i, file := range files {
			files[i] = filepath.Dir(file)
		}
		for _, dir := range slices.Compact(files) {
			issues, err := asmcheck.CheckDispatch(dir, "linux", arch)
			if err != nil {
				t.Errorf("%s on %s: %v", dir, arch, err)
			}
			for _, issue := range issues {
				t.Errorf("%s on %s: %v", dir, arch, issue)
			}
		}
	}
}
