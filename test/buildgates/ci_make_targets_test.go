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
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// uncalledTargetsHeading is the section of ciCoverageDoc whose table rows name
// the make test targets no workflow calls: `make X` in the first cell (more
// than one is allowed), the reason in the second.
const uncalledTargetsHeading = "## Make targets that no workflow calls"

var (
	// makeRuleLine matches a rule line and captures its target names and what
	// follows the colon. A `:=` assignment does not match.
	makeRuleLine = regexp.MustCompile(`^([A-Za-z][\w-]*(?: +[A-Za-z][\w-]*)*) *:([^=:].*)?$`)
	// targetVariable matches what follows the colon of a target-specific
	// variable, which defines no rule.
	targetVariable = regexp.MustCompile(`^\s*(?:export\s+)?\w+\s*[:?+]?=`)
	// testTargetName matches the names of the targets that run tests.
	testTargetName = regexp.MustCompile(`^(?:test|integration-test|interop-test|perf-test)(?:-[\w-]+)?$`)
	// makeCommand matches a make invocation at a command position and
	// captures its arguments.
	makeCommand = regexp.MustCompile(`(?:^|[;&|({"'])\s*(?:\w+=\S*\s+)*make((?:[ \t]+[^\s;&|"')]+)+)`)
	// fipsTestTags captures the tags of a go test command under fips140=only.
	fipsTestTags = regexp.MustCompile(`fips140=only go test[^\n]* -tags '([^']*)'`)
	// docMakeTarget matches a `make X` code span.
	docMakeTarget = regexp.MustCompile("`make ([\\w-]+)`")
)

// makeTestTargets lists the test targets a Makefile defines.
func makeTestTargets(makefile string) []string {
	var targets []string
	for _, line := range strings.Split(makefile, "\n") {
		m := makeRuleLine.FindStringSubmatch(line)
		if m == nil || targetVariable.MatchString(m[2]) {
			continue
		}
		for _, name := range strings.Fields(m[1]) {
			if testTargetName.MatchString(name) && !slices.Contains(targets, name) {
				targets = append(targets, name)
			}
		}
	}
	return targets
}

// calledMakeTargets returns the words that follow make in the run steps of a
// workflow. Comments and echoed text are no call.
func calledMakeTargets(workflow string) (map[string]bool, error) {
	var doc struct {
		Jobs map[string]struct {
			Steps []struct {
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(workflow), &doc); err != nil {
		return nil, fmt.Errorf("parse the workflow: %w", err)
	}
	called := map[string]bool{}
	for _, job := range doc.Jobs {
		for _, step := range job.Steps {
			for _, line := range strings.Split(strings.ReplaceAll(step.Run, "\\\n", " "), "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "echo ") || strings.HasPrefix(line, "printf ") {
					continue
				}
				for _, m := range makeCommand.FindAllStringSubmatch(line, -1) {
					for _, word := range strings.Fields(m[1]) {
						called[word] = true
					}
				}
			}
		}
	}
	return called, nil
}

// uncalledTargetReasons reads the uncalledTargetsHeading section of the
// coverage page: each target its tables name, with the reason beside it.
func uncalledTargetReasons(doc string) map[string]string {
	reasons := map[string]string{}
	_, section, found := strings.Cut(doc, "\n"+uncalledTargetsHeading+"\n")
	if !found {
		return reasons
	}
	section, _, _ = strings.Cut(section, "\n## ")
	for _, line := range strings.Split(section, "\n") {
		cells := strings.SplitN(strings.Trim(strings.TrimSpace(line), "|"), "|", 2)
		if !strings.HasPrefix(line, "|") || len(cells) != 2 {
			continue
		}
		for _, m := range docMakeTarget.FindAllStringSubmatch(cells[0], -1) {
			reasons[m[1]] = strings.TrimSpace(cells[1])
		}
	}
	return reasons
}

// makeTargetFindings compares the test targets, the targets a workflow calls
// and the coverage page's reasons.
func makeTargetFindings(targets []string, called map[string]bool, reasons map[string]string) []string {
	var findings []string
	for _, target := range targets {
		reason, listed := reasons[target]
		switch {
		case called[target] && listed:
			findings = append(findings, fmt.Sprintf("a workflow calls make %s, and %s lists it as called by none: remove the row", target, ciCoverageDoc))
		case !called[target] && !listed:
			findings = append(findings, fmt.Sprintf("no workflow calls make %s: call it, or give the reason in the %q table of %s", target, uncalledTargetsHeading, ciCoverageDoc))
		case listed && reason == "":
			findings = append(findings, fmt.Sprintf("%s lists make %s with no reason", ciCoverageDoc, target))
		}
	}
	for target := range reasons {
		if !slices.Contains(targets, target) {
			findings = append(findings, fmt.Sprintf("%s lists make %s, which is no test target of the Makefile", ciCoverageDoc, target))
		}
	}
	slices.Sort(findings)
	return findings
}

func TestMakeTargetGateParsers(t *testing.T) {
	makefile := strings.Join([]string{
		"test: checks ## Run",
		"test-a test-b:",
		"test-a: FOO := bar",
		"integration-test-x:",
		"test-timeout := 10m",
		"\ttest-in-recipe: no",
		"testing: x",
		"bench-a:",
	}, "\n")
	if got, want := makeTestTargets(makefile), []string{"test", "test-a", "test-b", "integration-test-x"}; !slices.Equal(got, want) {
		t.Errorf("makeTestTargets = %v; want %v", got, want)
	}

	called, err := calledMakeTargets(`
jobs:
  a:
    steps:
      - name: make test-named
      - run: make test-plain SHARD=0
      - run: |
          # make test-comment
          echo "run make test-echoed"
          set -e; FOO=1 make -k test-list1 test-list2 2>&1 | tee log
          scripts/in-image.sh "$IMAGE" "make test-quoted && make test-chained"
          x=$(make -s test-substituted)
          remake test-other
`)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"test-plain", "test-list1", "test-list2", "test-quoted", "test-chained", "test-substituted"} {
		if !called[name] {
			t.Errorf("calledMakeTargets misses %s", name)
		}
	}
	for _, name := range []string{"test-named", "test-comment", "test-echoed", "test-other"} {
		if called[name] {
			t.Errorf("calledMakeTargets counts %s, which no step runs", name)
		}
	}
	if _, err := calledMakeTargets("jobs: ["); err == nil {
		t.Error("calledMakeTargets accepts a workflow that does not parse")
	}

	reasons := uncalledTargetReasons("# P\n\n| `make test-before` | no |\n\n" + uncalledTargetsHeading +
		"\n\n| Target | Why |\n|---|---|\n| `make test-a`, `make test-b` | needs a GPU |\n| `make test-c` | |\n\n## Next\n\n| `make test-after` | no |\n")
	if len(reasons) != 3 || reasons["test-a"] != "needs a GPU" || reasons["test-b"] != "needs a GPU" || reasons["test-c"] != "" {
		t.Errorf("uncalledTargetReasons = %v; want test-a and test-b with their reason, test-c with none", reasons)
	}
}

func TestMakeTargetFindings(t *testing.T) {
	cases := map[string]struct {
		called  map[string]bool
		reasons map[string]string
		want    string
	}{
		"called":            {map[string]bool{"test-a": true}, nil, ""},
		"listed":            {nil, map[string]string{"test-a": "needs a GPU"}, ""},
		"neither":           {nil, nil, "no workflow calls make test-a"},
		"both":              {map[string]bool{"test-a": true}, map[string]string{"test-a": "x"}, "remove the row"},
		"no reason":         {nil, map[string]string{"test-a": ""}, "with no reason"},
		"names no target":   {map[string]bool{"test-a": true}, map[string]string{"test-gone": "x"}, "no test target"},
		"called by another": {map[string]bool{"test-b": true}, nil, "no workflow calls make test-a"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := makeTargetFindings([]string{"test-a"}, tc.called, tc.reasons)
			if tc.want == "" {
				if len(got) != 0 {
					t.Errorf("findings = %v; want none", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], tc.want) {
				t.Errorf("findings = %v; want one with %q", got, tc.want)
			}
		})
	}
}

// TestFIPSShardRunsTheTaggedTests proves the FIPS shard, which nightly.yml
// runs, tests under fips140=only with the rest, mcp and rag tags, and that the
// coverage page names every unit-test tag it leaves out (#3438).
func TestFIPSShardRunsTheTaggedTests(t *testing.T) {
	called, err := calledMakeTargets(readRepoFile(t, ".github/workflows/nightly.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !called["test-fips-shard"] {
		t.Error("nightly.yml does not call make test-fips-shard")
	}

	cmd := exec.Command("make", "-n", "--no-print-directory", "test-fips-shard", "SHARD=0", "SHARDS=1", "GO_BUILD_TAGS=")
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n test-fips-shard: %v\n%s", err, out)
	}
	m := fipsTestTags.FindStringSubmatch(string(out))
	if m == nil {
		t.Fatalf("make test-fips-shard runs no go test -tags '...' under fips140=only:\n%s", out)
	}
	tags := strings.Fields(m[1])
	for _, tag := range []string{"rest", "mcp", "rag"} {
		if !slices.Contains(tags, tag) {
			t.Errorf("make test-fips-shard tests with the tags %v, without %s", tags, tag)
		}
	}

	doc := readFile(t, filepath.Join(repoRoot, filepath.FromSlash(ciCoverageDoc)))
	_, section, _ := strings.Cut(doc, "\n## FIPS coverage by build tag\n")
	section, _, _ = strings.Cut(section, "\n## ")
	for _, tag := range strings.Fields(makeVar(t, "TEST_TAGS")) {
		if !slices.Contains(tags, tag) && !strings.Contains(section, "`"+tag+"`") {
			t.Errorf("make test-fips-shard leaves out the %s tag, and the FIPS section of %s does not say why", tag, ciCoverageDoc)
		}
	}
}

// TestMakeTestTargetsRunInCIOrGiveAReason proves every make test target is
// called by a workflow or listed on the coverage page with the reason it is
// not (#3438).
func TestMakeTestTargetsRunInCIOrGiveAReason(t *testing.T) {
	targets := makeTestTargets(readRepoFile(t, "Makefile"))
	if len(targets) < 50 {
		t.Fatalf("found %d make test targets (%v); the parser is broken", len(targets), targets)
	}
	// The interop legs are a pattern rule over INTEROP_LEGS.
	for _, leg := range strings.Fields(makeVar(t, "INTEROP_LEGS")) {
		targets = append(targets, "interop-test-"+leg)
	}

	called := map[string]bool{}
	// ci.yml's unit-pass matrix runs `make ${{ matrix.pass }}` over
	// UNIT_PASSES (TestUnitPassMatrixMatchesTheMakefile).
	for _, pass := range strings.Fields(makeVar(t, "UNIT_PASSES")) {
		called[pass] = true
	}
	for name, body := range repoWorkflows(t) {
		words, err := calledMakeTargets(string(body))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for word := range words {
			called[word] = true
		}
	}

	doc := readFile(t, filepath.Join(repoRoot, filepath.FromSlash(ciCoverageDoc)))
	for _, finding := range makeTargetFindings(targets, called, uncalledTargetReasons(doc)) {
		t.Error(finding)
	}
}
