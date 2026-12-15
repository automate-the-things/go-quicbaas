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
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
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

// TestFIPSGateRefusesABadExclusion runs the gate's recipe for real over a
// one-package scope. An exclusion that names no package, and one that leaves
// nothing to test, both fail before any test runs. The second also proves that
// FIPS_EXCLUDE is wired into the package filter: were it not, the gate would
// run the package and succeed. A dry run cannot show either with the list
// empty.
func TestFIPSGateRefusesABadExclusion(t *testing.T) {
	const scope = "./pkg/policy/documents"
	cases := []struct{ name, exclude, want string }{
		{"names no package", "./pkg/no-such-package", "a FIPS_EXCLUDE entry names no package"},
		{"leaves nothing to test", scope, "FIPS_EXCLUDE leaves no package to test"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("make", "-s", "--no-print-directory", "-C", repoRoot, fipsGateTarget,
				"SHARDS=1", "FIPS_PKGS="+scope, "FIPS_EXCLUDE="+tc.exclude) // #nosec G204 -- fixed make binary, test-owned arguments
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("make %s FIPS_EXCLUDE=%s succeeded, want a refusal:\n%s", fipsGateTarget, tc.exclude, out)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Errorf("make %s FIPS_EXCLUDE=%s failed without %q:\n%s", fipsGateTarget, tc.exclude, tc.want, out)
			}
		})
	}
}

// fipsDocCitation is one test the Scoped FIPS Gate section of the
// security-hardening guide cites for a refusal: `TestName` (`path_test.go`).
// docHeading is the start of the next heading of level 1 to 3: where a
// `###` section of the guide ends.
var docHeading = regexp.MustCompile(`\n#{1,3} `)

var fipsDocCitation = regexp.MustCompile("`(Test\\w+)` \\(`([\\w./-]+_test\\.go)`\\)")

// TestFIPSGateDocCitesTestsThatExist holds the guide's Scoped FIPS Gate section
// to the code: every refusal it names cites the test that pins it, and each
// cited test is defined in the file the guide names.
func TestFIPSGateDocCitesTestsThatExist(t *testing.T) {
	doc := readFile(t, filepath.Join(repoRoot, "docs", "security-hardening", "engineering.md"))
	start := strings.Index(doc, "### Scoped FIPS Gate")
	if start < 0 {
		t.Fatal("docs/security-hardening/engineering.md has no Scoped FIPS Gate section")
	}
	section := doc[start:]
	if loc := docHeading.FindStringIndex(section[1:]); loc != nil {
		section = section[:loc[0]+1]
	}
	cites := fipsDocCitation.FindAllStringSubmatch(section, -1)
	if len(cites) < 2 {
		t.Fatalf("the Scoped FIPS Gate section cites %d tests, want one per refusal it names (at least 2)", len(cites))
	}
	for _, c := range cites {
		name, file := c[1], c[2]
		src, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(file))) // #nosec G304 -- path from the repo's own docs, under repoRoot
		if err != nil {
			t.Errorf("the guide cites %s in %s, which cannot be read: %v", name, file, err)
			continue
		}
		if !strings.Contains(string(src), "func "+name+"(t *testing.T)") {
			t.Errorf("the guide cites %s in %s, which does not define it", name, file)
		}
	}
}

// TestFIPSConformanceStatesTheGateIsNotRequired holds test-fips-conformance's
// closing note to CI: while test-fips-gate is not one of UNIT_PASSES (the
// required unit-pass matrix), the note says it is not a required check and
// names nightly's test-fips-shard as the automatic full run, rather than
// implying every package is enforced.
func TestFIPSConformanceStatesTheGateIsNotRequired(t *testing.T) {
	if slices.Contains(unitPassLegs(t), fipsGateTarget) {
		t.Skip(fipsGateTarget + " is a required unit pass; the note's caveat no longer applies")
	}
	out := makeDryRun(t, filepath.Join(repoRoot, "Makefile"), "test-fips-conformance", "SHARDS=1")
	for _, w := range []string{"make test-fips-gate", "not a required check", "test-fips-shard"} {
		if !strings.Contains(out, w) {
			t.Errorf("make -n test-fips-conformance does not say %q:\n%s", w, out)
		}
	}
}
