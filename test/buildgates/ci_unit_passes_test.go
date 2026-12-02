package buildgates

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// unitPassLegs is the CI unit-passes matrix as the Makefile prints it.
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

// unitPassesFindings checks a ci.yml's unit-passes job against the legs:
// the matrix names every leg in order and does not fail fast, a step runs
// `make unit-pass-${{ matrix.pass }}` with GO_BUILD_TAGS, no step uploads an
// artifact (the coverage profile comes only from the race shards), and
// coverage and CI Gate both need unit-passes.
func unitPassesFindings(ci []byte, legs []string) []string {
	var wf struct {
		Jobs map[string]struct {
			Needs    []string `yaml:"needs"`
			Strategy struct {
				FailFast *bool `yaml:"fail-fast"`
				Matrix   struct {
					Pass []string `yaml:"pass"`
				} `yaml:"matrix"`
			} `yaml:"strategy"`
			Steps []struct {
				Uses string `yaml:"uses"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(ci, &wf); err != nil {
		return []string{"parse ci.yml: " + err.Error()}
	}
	job, ok := wf.Jobs["unit-passes"]
	if !ok {
		return []string{"ci.yml has no unit-passes job"}
	}
	var findings []string
	if !slices.Equal(job.Strategy.Matrix.Pass, legs) {
		findings = append(findings, fmt.Sprintf("unit-passes matrix pass = %v; want %v (make -s unit-pass-list)", job.Strategy.Matrix.Pass, legs))
	}
	if job.Strategy.FailFast == nil || *job.Strategy.FailFast {
		findings = append(findings, "unit-passes strategy.fail-fast is not false: one red leg would cancel the others")
	}
	runs := 0
	for _, s := range job.Steps {
		if strings.Contains(s.Run, "make unit-pass-${{ matrix.pass }}") && strings.Contains(s.Run, "GO_BUILD_TAGS='$GO_BUILD_TAGS'") {
			runs++
		}
		if strings.Contains(s.Uses, "upload-artifact") {
			findings = append(findings, "unit-passes uploads an artifact ("+s.Uses+"); coverage reads only the race shards' coverage-shard-* profiles")
		}
	}
	if runs != 1 {
		findings = append(findings, fmt.Sprintf("unit-passes has %d steps running make unit-pass-${{ matrix.pass }} GO_BUILD_TAGS='$GO_BUILD_TAGS'; want 1", runs))
	}
	for _, j := range []string{"coverage", "ci-gate"} {
		if !slices.Contains(wf.Jobs[j].Needs, "unit-passes") {
			findings = append(findings, j+" does not need unit-passes")
		}
	}
	return findings
}

// unitPassesFixture is a workflow holding only what unitPassesFindings reads.
const unitPassesFixture = `jobs:
  coverage:
    needs: [preflight, unit, unit-passes]
  ci-gate:
    needs: [preflight, unit, coverage, unit-passes]
  unit-passes:
    strategy:
      fail-fast: false
      matrix:
        pass: [sdk, minimal, standard, lean, tooling]
    steps:
      - uses: actions/checkout@v4
      - name: make unit-pass-${{ matrix.pass }}
        run: scripts/in-toolchain-image.sh "$TOOLCHAIN_IMAGE" "make unit-pass-${{ matrix.pass }} GO_BUILD_TAGS='$GO_BUILD_TAGS'"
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
		{name: "lean removed from the matrix", from: "standard, lean, tooling", to: "standard, tooling", want: "unit-passes matrix pass"},
		{name: "fail-fast on", from: "fail-fast: false", to: "fail-fast: true", want: "fail-fast"},
		{name: "the leg's make target lost", from: `"make unit-pass-${{ matrix.pass }} GO`, to: `"make coverage-passes GO`, want: "steps running make unit-pass"},
		{name: "GO_BUILD_TAGS lost", from: ` GO_BUILD_TAGS='$GO_BUILD_TAGS'"`, to: `"`, want: "steps running make unit-pass"},
		{name: "coverage does not wait", from: "needs: [preflight, unit, unit-passes]", to: "needs: [preflight, unit]", want: "coverage does not need"},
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

// TestUnitPassLegsKeepEveryPass: together the unit-pass legs still run
// every test of make coverage-passes: the Go SDK under -race, the three tag
// passes (filtered, each with its tag set), the tooling tests and the worker
// image package tests, and the tooling leg keeps the TEST_CHECKS validations.
func TestUnitPassLegsKeepEveryPass(t *testing.T) {
	legs := unitPassLegs(t)
	var commands []string
	for _, leg := range legs {
		commands = append(commands, shellCommands(makeDryRun(t, makefilePath, "unit-pass-"+leg, "GO_BUILD_TAGS="))...)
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
			return strings.HasPrefix(c, "else go test -p 2 ") && strings.HasSuffix(c, " -tags '"+tags+"' $pkgs")
		}
	}
	for name, match := range want {
		if !slices.ContainsFunc(commands, match) {
			t.Errorf("no unit-pass leg runs %s", name)
		}
	}
	if !strings.Contains(readFile(t, makefilePath), "\nunit-pass-tooling: $(TEST_CHECKS) ") {
		t.Error("Makefile: unit-pass-tooling does not depend on $(TEST_CHECKS); the checks of make coverage-passes would be lost")
	}
}
