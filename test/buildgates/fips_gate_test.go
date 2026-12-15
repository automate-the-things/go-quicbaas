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
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// fipsGateTarget is the scoped FIPS gate (#772; owner ruling #114 and SPEC
// security-hardening: "The scoped FIPS gate runs on push"): a Makefile target
// that ci.yml runs as one leg of the required unit-pass matrix.
const fipsGateTarget = "test-fips-gate"

// fipsExcludeLine is the only accepted shape of a FIPS_EXCLUDE entry: one
// package directory and a comment that cites the issue fixing it.
var fipsExcludeLine = regexp.MustCompile(`^FIPS_EXCLUDE \+= (\./[A-Za-z0-9/_.-]+) +# .*#\d+`)

// TestFIPSGateRunsOnPush pins the scoped fips140=only gate on the push path.
// test-fips-gate must be one of the Makefile's UNIT_PASSES and a leg of
// ci.yml's unit-pass matrix. That matrix's unit-passes aggregate must be one
// CI Gate requires in the code tier (it skips only on a docs-only pull request),
// and neither job may be schedule- or dispatch-only. nightly.yml's full run
// doesn't count, because no merge waits on it.
func TestFIPSGateRunsOnPush(t *testing.T) {
	if !slices.Contains(unitPassLegs(t), fipsGateTarget) {
		t.Errorf("the Makefile's UNIT_PASSES has no %s leg: the scoped FIPS gate is off the push path (#772)", fipsGateTarget)
	}
	body := readFile(t, ciWorkflowPath)
	var wf unitPassWorkflow
	if err := yaml.Unmarshal([]byte(body), &wf); err != nil {
		t.Fatalf("parse ci.yml: %v", err)
	}
	if !slices.Contains(wf.Jobs["unit-pass"].Strategy.Matrix.Pass, fipsGateTarget) {
		t.Errorf("ci.yml's unit-pass matrix has no %s leg: the scoped FIPS gate is off the push path (#772)", fipsGateTarget)
	}

	_, bodies := ciJobs(t, body)
	ifLine := regexp.MustCompile(`(?m)^    if: (.*)$`)
	for _, name := range []string{"unit-pass", "unit-passes"} {
		job, ok := bodies[name]
		if !ok {
			t.Fatalf("ci.yml has no %q job", name)
		}
		cond := ""
		if m := ifLine.FindStringSubmatch(job); m != nil {
			cond = m[1]
		}
		for _, event := range []string{"schedule", "workflow_dispatch"} {
			if strings.Contains(cond, event) {
				t.Errorf("the %q job's `if:` (%s) names %s; the gate runs on every push", name, cond, event)
			}
		}
	}

	const aggregate = "unit-passes"
	if nonGatingJobs[aggregate] {
		t.Errorf("%q is listed in nonGatingJobs; the FIPS gate is required", aggregate)
	}
	gate := bodies[gateJobName]
	if !slices.Contains(gateNeeds(t, gate), aggregate) {
		t.Errorf("%s does not need %q", gateJobName, aggregate)
	}
	if tier := gateChecks(gate)[aggregate]; tier != "code" {
		t.Errorf("%s checks %q as %q; want code (skipped only on a docs-only pull request)", gateJobName, aggregate, tier)
	}
}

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
