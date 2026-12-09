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

// TestFIPSGateExcludesOnlyWithAnIssue pins the Makefile's FIPS_EXCLUDE rules
// that test-fips-gate enforces at run time: each entry names one package and
// a remediation issue, with no duplicates.
func TestFIPSGateExcludesOnlyWithAnIssue(t *testing.T) {
	makefile := readFile(t, filepath.Join(repoRoot, "Makefile"))
	if !strings.Contains(makefile, "\ntest-fips-gate:") {
		t.Fatal("the Makefile has no test-fips-gate target")
	}
	if !strings.Contains(makefile, "\nFIPS_EXCLUDE :=\n") {
		t.Fatal("the Makefile does not start FIPS_EXCLUDE empty (`FIPS_EXCLUDE :=`)")
	}
	entry := regexp.MustCompile(`^FIPS_EXCLUDE \+= (\./[A-Za-z0-9/_.-]+) +# .*#\d+`)
	seen := map[string]bool{}
	for _, line := range strings.Split(makefile, "\n") {
		if !strings.HasPrefix(line, "FIPS_EXCLUDE +=") {
			continue
		}
		m := entry.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("FIPS_EXCLUDE line %q is not one package path with a `# ... #<issue>` comment", line)
			continue
		}
		if seen[m[1]] {
			t.Errorf("FIPS_EXCLUDE lists %s twice", m[1])
		}
		seen[m[1]] = true
	}
}
