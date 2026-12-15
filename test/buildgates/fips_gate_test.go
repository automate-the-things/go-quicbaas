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

// fipsGateTarget is the scoped FIPS gate (#772): a Makefile target that runs
// the root module under fips140=only minus FIPS_EXCLUDE. It is not a leg of
// ci.yml's required unit-pass matrix yet: SPEC security-hardening makes it a
// required check in a CI change of its own, not in this row's PR.
const fipsGateTarget = "test-fips-gate"

// fipsExcludeLine is the only accepted shape of a FIPS_EXCLUDE entry: one
// package directory and a comment that cites the issue fixing it.
var fipsExcludeLine = regexp.MustCompile(`^FIPS_EXCLUDE \+= (\./[A-Za-z0-9/_.-]+) +# .*#\d+`)

// fipsExcludeEntries returns the package paths of the Makefile's
// FIPS_EXCLUDE += lines, in order, and the lines that are not well formed.
func fipsExcludeEntries(makefile string) (paths, malformed []string) {
	for _, line := range strings.Split(makefile, "\n") {
		if !strings.HasPrefix(line, "FIPS_EXCLUDE +=") {
			continue
		}
		m := fipsExcludeLine.FindStringSubmatch(line)
		if m == nil {
			malformed = append(malformed, line)
			continue
		}
		paths = append(paths, m[1])
	}
	return paths, malformed
}

// TestFIPSGateExcludesOnlyWithAnIssue pins the rules of the scoped FIPS
// gate's exclusion list: every entry names one existing package directory,
// once, and cites the issue that removes it from the list.
func TestFIPSGateExcludesOnlyWithAnIssue(t *testing.T) {
	makefile := readFile(t, filepath.Join(repoRoot, "Makefile"))
	if !strings.Contains(makefile, "\n"+fipsGateTarget+":") {
		t.Fatal("Makefile has no test-fips-gate target")
	}
	if !strings.Contains(makefile, "\nFIPS_EXCLUDE :=\n") {
		t.Fatal("Makefile does not start FIPS_EXCLUDE empty with `FIPS_EXCLUDE :=`")
	}

	paths, malformed := fipsExcludeEntries(makefile)
	for _, line := range malformed {
		t.Errorf("FIPS_EXCLUDE entry is not `FIPS_EXCLUDE += ./<dir>  # <reason> (#<issue>)`: %q", line)
	}
	seen := map[string]bool{}
	for _, path := range paths {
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
	makefile := filepath.Join(repoRoot, "Makefile")
	out := makeDryRun(t, makefile, fipsGateTarget, "SHARDS=1")
	want := []string{
		"GOFIPS140=latest GODEBUG=fips140=only",
		"-count=1",
	}
	if paths, _ := fipsExcludeEntries(readFile(t, makefile)); len(paths) > 0 {
		want = append(want, "go list "+paths[0])
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("make -n test-fips-gate does not contain %q:\n%s", w, out)
		}
	}
}
