// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package buildgates

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fipsExcludeLine is the only accepted shape of a FIPS_EXCLUDE entry: one
// package directory and a comment that cites the issue fixing it.
var fipsExcludeLine = regexp.MustCompile(`^FIPS_EXCLUDE \+= (\./[A-Za-z0-9/_.-]+) +# .*#\d+`)

// TestFIPSGateExcludesOnlyWithAnIssue pins the rules of the scoped FIPS
// gate's exclusion list: every entry names one existing package directory,
// once, and cites the issue that removes it from the list.
func TestFIPSGateExcludesOnlyWithAnIssue(t *testing.T) {
	makefile := readFile(t, filepath.Join(repoRoot, "Makefile"))
	if !strings.Contains(makefile, "\ntest-fips-gate:") {
		t.Fatal("Makefile has no test-fips-gate target")
	}
	if !strings.Contains(makefile, "\nFIPS_EXCLUDE :=\n") {
		t.Fatal("Makefile does not start FIPS_EXCLUDE empty with `FIPS_EXCLUDE :=`")
	}

	seen := map[string]bool{}
	for _, line := range strings.Split(makefile, "\n") {
		if !strings.HasPrefix(line, "FIPS_EXCLUDE +=") {
			continue
		}
		m := fipsExcludeLine.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("FIPS_EXCLUDE entry is not `FIPS_EXCLUDE += ./<dir>  # <reason> (#<issue>)`: %q", line)
			continue
		}
		path := m[1]
		if seen[path] {
			t.Errorf("FIPS_EXCLUDE lists %s twice", path)
		}
		seen[path] = true
		info, err := os.Stat(filepath.Join(repoRoot, path))
		if err != nil {
			t.Errorf("FIPS_EXCLUDE entry %s is stale and excludes nothing: %v", path, err)
			continue
		}
		if !info.IsDir() {
			t.Errorf("FIPS_EXCLUDE entry %s is not a package directory", path)
		}
	}
}

// TestFIPSGateRunsUnderFIPSOnly checks that the gate's recipe runs the tests
// under GODEBUG=fips140=only, uncached, and passes the exclusions to go list.
func TestFIPSGateRunsUnderFIPSOnly(t *testing.T) {
	out := makeDryRun(t, filepath.Join(repoRoot, "Makefile"), "test-fips-gate", "SHARDS=1")
	for _, want := range []string{
		"GOFIPS140=latest GODEBUG=fips140=only",
		"-count=1",
		"go list ./pkg/api/grpc",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("make -n test-fips-gate does not contain %q:\n%s", want, out)
		}
	}
}
