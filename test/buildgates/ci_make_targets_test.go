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

// makeAssignment matches a NAME=value argument of make with a quoted value.
const makeAssignment = `\w+=(?:'[^']*'|"[^"]*")`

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
	// captures its arguments. A quoted value belongs to its NAME= argument.
	makeCommand = regexp.MustCompile(`(?:^|[;&|({"'])\s*(?:\w+=\S*\s+)*make((?:[ \t]+(?:` + makeAssignment + `|[^\s;&|"')]+))+)`)
	// makeArgument matches one argument of what makeCommand captures.
	makeArgument = regexp.MustCompile(makeAssignment + `|\S+`)
	// goListCommand captures the arguments of a go list whose output a recipe
	// reads.
	goListCommand = regexp.MustCompile(`\$\(go list ([^\n)]*)\)`)
	// goTagsFlag captures the value of a quoted -tags flag.
	goTagsFlag = regexp.MustCompile(`(?:^| )-tags '([^']*)'`)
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

// stripShellComment drops the comment of a shell line. A # that starts a word
// inside quotes comments out the rest of the quoted text, which may be a
// command line for another shell: at worst a target there is not credited, and
// the gate says so.
func stripShellComment(line string) string {
	var out strings.Builder
	var quote byte
	wordStart, dropping := true, false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '\\' && quote != '\'' && i+1 < len(line) {
			if !dropping {
				out.WriteString(line[i : i+2])
			}
			i++
			wordStart = false
			continue
		}
		switch {
		case quote != 0 && c == quote:
			quote, dropping, wordStart = 0, false, false
		case quote == 0 && (c == '\'' || c == '"'):
			// The quoted text can start with a comment only if it starts a word.
			quote = c
		case c == '#' && wordStart:
			if quote == 0 {
				return out.String()
			}
			dropping = true
		default:
			wordStart = strings.IndexByte(" \t;&|(", c) >= 0
		}
		if !dropping {
			out.WriteByte(c)
		}
	}
	return out.String()
}

// makeRunsNoRecipe reports whether an argument makes make run no recipe:
// a dry run, a question, a touch, the help or the version.
func makeRunsNoRecipe(arg string) bool {
	switch arg {
	case "--dry-run", "--just-print", "--recon", "--question", "--touch", "--help", "--version":
		return true
	}
	if !strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "--") {
		return false
	}
	for _, flag := range arg[1:] {
		if strings.ContainsRune("nqthv", flag) {
			return true
		}
		if strings.ContainsRune("CEIOWfjlo", flag) {
			return false // the rest is this flag's value
		}
	}
	return false
}

// calledMakeTargets returns the arguments of the make commands in the run
// steps of a workflow. Comments, echoed text and dry runs are no call.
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
				for _, m := range makeCommand.FindAllStringSubmatch(stripShellComment(line), -1) {
					args := makeArgument.FindAllString(m[1], -1)
					if slices.ContainsFunc(args, makeRunsNoRecipe) {
						continue
					}
					for _, arg := range args {
						called[arg] = true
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
          make test-before # test-commented; make test-commented2
          scripts/in-image.sh "$IMAGE" "make test-inner # test-commented3; make test-commented4" && make test-after-quote
          make X='a # b' test-after-assignment Y="test-value z" test-last
          make -n test-dry1
          make test-dry2 -n
          make -sn test-dry3; make --dry-run test-dry4; make --just-print test-dry5; make --recon test-dry6
          make GO_BUILD_TAGS='rest mcp' -n test-dry7
          make -q test-dry8; make --question test-dry9; make -t test-dry10; make --touch test-dry11
          make -fnightly.mk -j4 --no-print-directory test-flags
          make -n test-dry12 && make test-after-dry
`)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"test-plain", "test-list1", "test-list2", "test-quoted", "test-chained", "test-substituted",
		"test-before", "test-inner", "test-after-quote", "test-after-assignment", "test-last", "test-flags", "test-after-dry"} {
		if !called[name] {
			t.Errorf("calledMakeTargets misses %s", name)
		}
	}
	notRun := []string{"test-named", "test-comment", "test-echoed", "test-other", "test-commented", "test-commented;",
		"test-commented2", "test-commented3", "test-commented4", "test-value"}
	for i := 1; i <= 12; i++ {
		notRun = append(notRun, fmt.Sprintf("test-dry%d", i))
	}
	for _, name := range notRun {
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

// goListTagFindings checks that each go list a recipe reads its packages from
// carries the build tags of its test command: a package whose files all need a
// tag is missing from a list made without it, so no test of it runs.
func goListTagFindings(recipe, testTags string) []string {
	commands := goListCommand.FindAllStringSubmatch(recipe, -1)
	if len(commands) == 0 {
		return []string{"the recipe reads its packages from no go list"}
	}
	var findings []string
	for _, command := range commands {
		tags := goTagsFlag.FindStringSubmatch(command[1])
		switch {
		case tags == nil:
			findings = append(findings, fmt.Sprintf("go list %s has no -tags '...'; want the test command's '%s'", command[1], testTags))
		case !slices.Equal(strings.Fields(tags[1]), strings.Fields(testTags)):
			findings = append(findings, fmt.Sprintf("go list %s does not have the test command's tags '%s'", command[1], testTags))
		}
	}
	return findings
}

func TestGoListTagFindings(t *testing.T) {
	const discover, weigh = "pkgs=$(go list -tags 'rest rag' ./...) || exit 1; \\\n", "dirs=$(go list -tags 'rest rag' -f '{{.Dir}}' $pkgs)"
	cases := map[string]struct {
		recipe string
		want   []string
	}{
		"same tags":             {discover + weigh, nil},
		"discovery untagged":    {"pkgs=$(go list ./...); " + weigh, []string{"go list ./... has no -tags"}},
		"discovery lacks a tag": {"pkgs=$(go list -tags 'rest' ./...); " + weigh, []string{"go list -tags 'rest' ./... does not have"}},
		"weighing untagged":     {discover + "dirs=$(go list -f '{{.Dir}}' $pkgs)", []string{"{{.Dir}}' $pkgs has no -tags"}},
		"both untagged":         {"a=$(go list ./...); b=$(go list $a)", []string{"./... has no", "$a has no"}},
		"no go list":            {"go test -tags 'rest rag' ./...", []string{"no go list"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := goListTagFindings(tc.recipe, "rest rag")
			if len(got) != len(tc.want) {
				t.Fatalf("findings = %v; want %d with %v", got, len(tc.want), tc.want)
			}
			for i, want := range tc.want {
				if !strings.Contains(got[i], want) {
					t.Errorf("finding %q lacks %q", got[i], want)
				}
			}
		})
	}
}

// TestSDKGoLegRunsTheTaggedRAGTests proves test-sdk-go, a ci.yml unit-pass
// leg, runs the Go SDK's rag-tagged tests, which its untagged pass does not
// build (#3438).
func TestSDKGoLegRunsTheTaggedRAGTests(t *testing.T) {
	if !slices.Contains(strings.Fields(makeVar(t, "UNIT_PASSES")), "test-sdk-go") {
		t.Error("UNIT_PASSES has no test-sdk-go leg")
	}
	out := repoMakeDryRunVars(t, "test-sdk-go")
	for _, run := range []struct{ tags, tests, pkg, file string }{
		{"rag", "TestEmbeddedRAG", "./transport/embedded/", "handlers_rag_test.go"},
		{"rag", "TestRAGHandler_RoundTrip", "./transport/grpc/", "rag_handler_roundtrip_test.go"},
		{"mcp rag", "TestRAGClient_MCP", "./transport/mcp/", "rag_handler_test.go"},
	} {
		want := regexp.MustCompile(`(?m)^cd sdk/go && [^\n]*go test [^\n]*-tags '` + run.tags + `' -run '` + run.tests + `' ` + regexp.QuoteMeta(run.pkg) + `$`)
		if !want.MatchString(out) {
			t.Errorf("make test-sdk-go does not run %s of %s with the tags %q:\n%s", run.tests, run.pkg, run.tags, out)
		}
		tests := testFuncDecl.FindAllStringSubmatch(readRepoFile(t, "sdk/go/"+strings.TrimPrefix(run.pkg, "./")+run.file), -1)
		if len(tests) == 0 {
			t.Errorf("%s%s holds no test", run.pkg, run.file)
		}
		for _, m := range tests {
			if !strings.HasPrefix(m[1], run.tests) {
				t.Errorf("make test-sdk-go's -run %s leaves out %s of %s%s", run.tests, m[1], run.pkg, run.file)
			}
		}
	}
}

// TestCoveragePageCountsTheIntegrationShards proves the coverage page gives
// the integration job the number of shards its matrix has.
func TestCoveragePageCountsTheIntegrationShards(t *testing.T) {
	shards, _ := integrationShards(t)
	want := fmt.Sprintf("| Integration, %d shards (`integration`", len(shards))
	if !strings.Contains(readRepoFile(t, ciCoverageDoc), want) {
		t.Errorf("%s has no row that starts with %q", ciCoverageDoc, want)
	}
}

// TestFIPSShardRunsTheTaggedTests proves the FIPS shard, which nightly.yml
// runs, finds its packages and tests them under fips140=only with the rest, mcp
// and rag tags, and that the coverage page names every unit-test tag it leaves
// out (#3438).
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
	for _, finding := range goListTagFindings(string(out), m[1]) {
		t.Errorf("make test-fips-shard: %s", finding)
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
