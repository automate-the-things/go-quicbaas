package buildgates

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// unitPassLegs is UNIT_PASSES as the Makefile prints it: the CI unit-pass
// matrix legs besides checks, each run as `make <leg>`.
func unitPassLegs(t *testing.T) []string {
	t.Helper()
	cmd := exec.Command("make", "-s", "--no-print-directory", "unit-pass-list")
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("make -s unit-pass-list: %v", err)
	}
	legs := strings.Fields(string(out))
	if len(legs) == 0 {
		t.Fatal("make -s unit-pass-list printed no leg")
	}
	return legs
}

// unitPassStep is a ci.yml step as the unit-pass checks read it.
type unitPassStep struct {
	Uses string `yaml:"uses"`
	Run  string `yaml:"run"`
}

// unitPassNeeds is a job's needs, written as one job id or a list.
type unitPassNeeds []string

func (n *unitPassNeeds) UnmarshalYAML(v *yaml.Node) error {
	if v.Kind == yaml.ScalarNode {
		*n = []string{v.Value}
		return nil
	}
	var ids []string
	if err := v.Decode(&ids); err != nil {
		return err
	}
	*n = ids
	return nil
}

// unitPassMatrix is a job's strategy.matrix. A matrix given as one
// expression (the integration job's, built from integration-shards' output,
// #3518) has no pass list.
type unitPassMatrix struct {
	Pass []string `yaml:"pass"`
}

// UnmarshalYAML decodes a matrix mapping and leaves an expression empty.
func (m *unitPassMatrix) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return nil
	}
	type plain unitPassMatrix
	return n.Decode((*plain)(m))
}

// unitPassWorkflow is the part of ci.yml the unit-pass checks read.
type unitPassWorkflow struct {
	Jobs map[string]struct {
		Needs    unitPassNeeds `yaml:"needs"`
		Strategy struct {
			FailFast *bool          `yaml:"fail-fast"`
			Matrix   unitPassMatrix `yaml:"matrix"`
		} `yaml:"strategy"`
		Env   map[string]string `yaml:"env"`
		Steps []unitPassStep    `yaml:"steps"`
	} `yaml:"jobs"`
}

// unitPassesFindings checks a ci.yml's v1.80 unit-pass matrix against the
// legs (UNIT_PASSES): the unit-pass job's matrix is checks followed by every
// leg in order and does not fail fast, its env UNIT_PASSES names the legs,
// one step compares the matrix with `make -s print-UNIT_PASSES`, one step
// runs `make $targets` with GO_BUILD_TAGS, no step uploads an artifact (the
// coverage profile comes only from the race shards), the unit-passes
// aggregator needs unit-pass, and CI Gate needs both.
func unitPassesFindings(ci []byte, legs []string) []string {
	var wf unitPassWorkflow
	if err := yaml.Unmarshal(ci, &wf); err != nil {
		return []string{"parse ci.yml: " + err.Error()}
	}
	job, ok := wf.Jobs["unit-pass"]
	if !ok {
		return []string{"ci.yml has no unit-pass job"}
	}
	var findings []string
	wantPass := append([]string{"checks"}, legs...)
	if !slices.Equal(job.Strategy.Matrix.Pass, wantPass) {
		findings = append(findings, fmt.Sprintf("unit-pass matrix pass = %v; want %v (checks + make -s unit-pass-list)", job.Strategy.Matrix.Pass, wantPass))
	}
	if job.Strategy.FailFast == nil || *job.Strategy.FailFast {
		findings = append(findings, "unit-pass strategy.fail-fast is not false: one red leg would cancel the others")
	}
	if env := strings.Fields(job.Env["UNIT_PASSES"]); !slices.Equal(env, legs) {
		findings = append(findings, fmt.Sprintf("unit-pass env UNIT_PASSES = %v; want %v", env, legs))
	}
	checks, runs := 0, 0
	for _, s := range job.Steps {
		if strings.Contains(s.Run, "make -s print-UNIT_PASSES") {
			checks++
		}
		if strings.Contains(s.Run, "make $targets GO_BUILD_TAGS='$GO_BUILD_TAGS'") {
			runs++
		}
		if strings.Contains(s.Uses, "upload-artifact") {
			findings = append(findings, "unit-pass uploads an artifact ("+s.Uses+"); coverage reads only the race shards' coverage-shard-* profiles")
		}
	}
	if checks != 1 {
		findings = append(findings, fmt.Sprintf("unit-pass has %d steps checking the matrix with make -s print-UNIT_PASSES; want 1", checks))
	}
	if runs != 1 {
		findings = append(findings, fmt.Sprintf("unit-pass has %d steps running make $targets GO_BUILD_TAGS='$GO_BUILD_TAGS'; want 1", runs))
	}
	if !slices.Contains(wf.Jobs["unit-passes"].Needs, "unit-pass") {
		findings = append(findings, "unit-passes does not need unit-pass")
	}
	for _, j := range []string{"unit-pass", "unit-passes"} {
		if !slices.Contains(wf.Jobs["ci-gate"].Needs, j) {
			findings = append(findings, "ci-gate does not need "+j)
		}
	}
	return findings
}

// unitPassesFixture is a workflow holding only what unitPassesFindings reads,
// with the legs make -s unit-pass-list prints.
const unitPassesFixture = `jobs:
  ci-gate:
    needs: [preflight, unit, coverage, unit-pass, unit-passes]
  unit-pass:
    strategy:
      fail-fast: false
      matrix:
        pass: [checks, test-sdk-go, unit-pass-minimal, unit-pass-standard, unit-pass-lean, test-awskms, test-tooling, test-software-factory-worker, unit-pass-integration-tagged]
    env:
      UNIT_PASSES: test-sdk-go unit-pass-minimal unit-pass-standard unit-pass-lean test-awskms test-tooling test-software-factory-worker unit-pass-integration-tagged
    steps:
      - uses: actions/checkout@v4
      - name: Check the matrix against UNIT_PASSES
        run: |
          want=$(make -s print-UNIT_PASSES | sort)
      - name: make ${{ matrix.pass }}
        run: |
          scripts/in-toolchain-image.sh "$TOOLCHAIN_IMAGE" "make $targets GO_BUILD_TAGS='$GO_BUILD_TAGS'"
  unit-passes:
    needs: [preflight, unit-pass]
`

// TestUnitPassesCheckCatchesADroppedLeg: the check passes a well-formed
// job and reports each way a leg or its run could be lost.
func TestUnitPassesCheckCatchesADroppedLeg(t *testing.T) {
	legs := unitPassLegs(t)
	if f := unitPassesFindings([]byte(unitPassesFixture), legs); len(f) != 0 {
		t.Fatalf("the well-formed fixture has findings: %q", f)
	}
	cases := []struct {
		name, from, to, want string
	}{
		{name: "lean removed from the matrix", from: "unit-pass-standard, unit-pass-lean, ", to: "unit-pass-standard, ", want: "unit-pass matrix pass"},
		{name: "fail-fast on", from: "fail-fast: false", to: "fail-fast: true", want: "fail-fast"},
		{name: "the env list drifts", from: "UNIT_PASSES: test-sdk-go unit-pass-minimal", to: "UNIT_PASSES: test-sdk-go test-minimal", want: "env UNIT_PASSES"},
		{name: "the matrix checked against COVERAGE_PASSES", from: "make -s print-UNIT_PASSES", to: "make -s print-COVERAGE_PASSES", want: "print-UNIT_PASSES"},
		{name: "GO_BUILD_TAGS lost", from: ` GO_BUILD_TAGS='$GO_BUILD_TAGS'"`, to: `"`, want: "steps running make $targets"},
		{name: "the aggregator does not wait", from: "needs: [preflight, unit-pass]", to: "needs: [preflight]", want: "unit-passes does not need unit-pass"},
		{name: "CI Gate does not wait for the legs", from: "coverage, unit-pass, unit-passes]", to: "coverage, unit-passes]", want: "ci-gate does not need unit-pass"},
		{name: "an artifact upload", from: "actions/checkout@v4", to: "actions/upload-artifact@v4", want: "uploads an artifact"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Count(unitPassesFixture, tc.from) != 1 {
				t.Fatalf("fixture holds %q %d times, want once", tc.from, strings.Count(unitPassesFixture, tc.from))
			}
			mutated := strings.Replace(unitPassesFixture, tc.from, tc.to, 1)
			findings := unitPassesFindings([]byte(mutated), legs)
			if !slices.ContainsFunc(findings, func(f string) bool { return strings.Contains(f, tc.want) }) {
				t.Errorf("findings %q do not report %q", findings, tc.want)
			}
		})
	}
}

// TestUnitPassMatrixMatchesTheMakefile: the real ci.yml's unit-pass matrix
// runs checks plus exactly the Makefile's UNIT_PASSES.
func TestUnitPassMatrixMatchesTheMakefile(t *testing.T) {
	if f := unitPassesFindings([]byte(readFile(t, ciWorkflowPath)), unitPassLegs(t)); len(f) != 0 {
		t.Errorf("ci.yml unit-pass matrix: %q", f)
	}
}

// TestUnitPassLegsKeepEveryPass: together the unit-pass legs still run
// every test of make coverage-passes: the Go SDK under -race, the three tag
// passes (filtered, each with its tag set, on the TEST_CPU split), the
// tooling tests and the worker image package tests, and ci.yml's checks leg
// keeps the TEST_CHECKS validations.
func TestUnitPassLegsKeepEveryPass(t *testing.T) {
	legs := unitPassLegs(t)
	var commands []string
	for _, leg := range legs {
		commands = append(commands, shellCommands(makeDryRun(t, makefilePath, leg, "GO_BUILD_TAGS="))...)
	}
	tagSet := func(name string) string {
		cmd := exec.Command("make", "-s", "--no-print-directory", "--eval", "unitpassprint:;@echo $("+name+")", "unitpassprint", "GO_BUILD_TAGS=")
		cmd.Dir = repoRoot
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("print %s: %v", name, err)
		}
		return strings.TrimSpace(string(out))
	}
	want := map[string]func(string) bool{
		"the Go SDK under -race": func(c string) bool { return strings.Contains(c, "go test -v -race -count=1") },
		"the tooling tests": func(c string) bool {
			return strings.Contains(c, "go test ") && strings.HasSuffix(c, "./scripts/... ./test/buildgates/...")
		},
		"the worker image tests": func(c string) bool {
			return strings.Contains(c, "go test ") && strings.Contains(c, "./deployments/agents/software-factory-worker/...")
		},
	}
	for _, set := range []string{"MINIMAL_TEST_TAGS", "STANDARD_TEST_TAGS", "LEAN_TEST_TAGS"} {
		tags := tagSet(set)
		want["the "+set+" pass"] = func(c string) bool {
			return strings.HasPrefix(c, "else GOMAXPROCS=") && strings.Contains(c, " go test -p ") && strings.HasSuffix(c, " -tags '"+tags+"' $pkgs")
		}
	}
	for name, match := range want {
		if !slices.ContainsFunc(commands, match) {
			t.Errorf("no unit-pass leg runs %s", name)
		}
	}
	var wf unitPassWorkflow
	if err := yaml.Unmarshal([]byte(readFile(t, ciWorkflowPath)), &wf); err != nil {
		t.Fatalf("parse ci.yml: %v", err)
	}
	job := wf.Jobs["unit-pass"]
	if !slices.Contains(job.Strategy.Matrix.Pass, "checks") {
		t.Error("ci.yml: the unit-pass matrix has no checks leg; the TEST_CHECKS validations of make coverage-passes would be lost")
	}
	if !slices.ContainsFunc(job.Steps, func(s unitPassStep) bool { return strings.Contains(s.Run, "make -s print-TEST_CHECKS") }) {
		t.Error("ci.yml: no unit-pass step runs make -s print-TEST_CHECKS; the checks leg would not run the TEST_CHECKS validations")
	}
}
