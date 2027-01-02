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
	"bufio"
	"fmt"
	"go/build/constraint"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// ciCoverageDoc names the CI job of every suite outside the gating jobs'
// default runs, or why it stays out of CI (#3438).
const ciCoverageDoc = "docs/testing/ci-coverage.md"

// integrationTaggedOutsideLeg are the packages outside test/integration with
// integration-only tests that make unit-pass-integration-tagged does not run,
// each with the place that runs them or the reason none does.
var integrationTaggedOutsideLeg = map[string]string{
	// The compose command's CMD_E2E_PKGS: the rest1-2 integration shard.
	"cmd/quicbaasd": "github.com/jeremyhahn/go-quicbaas/cmd/quicbaasd",
	// A privileged container with a local registry and cgo: the
	// containerruntime-integration jobs of ci.yml and nightly.yml.
	"internal/containerruntime": "",
	// Benchmarks only: it has no test for a CI job to run.
	"test/benchmark": "",
}

// testFuncDecl captures the name of a top-level test function.
var testFuncDecl = regexp.MustCompile(`(?m)^func (Test\w+)\(`)

// needsIntegrationTag reports whether a //go:build expression holds with the
// integration tag set (and every other tag set, or every other tag unset) but
// fails in both of those assignments once integration is unset: the file
// builds only in an integration run.
func needsIntegrationTag(expr constraint.Expr) bool {
	builds := false
	for _, others := range []bool{true, false} {
		if expr.Eval(func(tag string) bool { return tag == "integration" || others }) {
			builds = true
		}
		if expr.Eval(func(tag string) bool { return tag != "integration" && others }) {
			return false
		}
	}
	return builds
}

// fileNeedsIntegrationTag reads the //go:build line of a Go file.
func fileNeedsIntegrationTag(t *testing.T, path string) bool {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || (strings.HasPrefix(line, "//") && !constraint.IsGoBuild(line)) {
			continue
		}
		if !constraint.IsGoBuild(line) {
			return false
		}
		expr, err := constraint.Parse(line)
		if err != nil {
			t.Fatalf("%s: parse %q: %v", path, line, err)
		}
		return needsIntegrationTag(expr)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return false
}

// integrationTaggedPackages lists, relative to the repository root, the
// directories outside test/integration, sdk and the frontend holding a test
// file that builds only with the integration tag.
func integrationTaggedPackages(t *testing.T) []string {
	t.Helper()
	skip := map[string]bool{".git": true, "node_modules": true, "vendor": true, "sdk": true, "testdata": true}
	seen := map[string]bool{}
	err := filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if skip[d.Name()] || rel == "test/integration" || (rel != "." && strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(rel, "_test.go") && fileNeedsIntegrationTag(t, path) {
			seen[filepath.ToSlash(filepath.Dir(rel))] = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk the repository: %v", err)
	}
	var pkgs []string
	for p := range seen {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)
	return pkgs
}

// liveForgeFiles hold pkg/sdlc's live forge suites, which need a forge and its
// credentials.
var liveForgeFiles = []string{
	"pkg/sdlc/forge_gitea_live_test.go",
	"pkg/sdlc/forge_github_live_test.go",
}

// offlineForgeTests are the tests of liveForgeFiles that need no forge, so the
// leg runs them.
var offlineForgeTests = []string{"TestGitHubLabelName_FitsGitHubsLimit"}

// liveForgeSkipFindings compares the tests a -skip pattern leaves out with the
// live forge tests, in both directions. testsByFile maps a test file to its
// tests.
func liveForgeSkipFindings(skip *regexp.Regexp, testsByFile map[string][]string) []string {
	var findings []string
	for _, file := range liveForgeFiles {
		live := slices.DeleteFunc(slices.Clone(testsByFile[file]), func(test string) bool {
			return slices.Contains(offlineForgeTests, test)
		})
		if len(live) == 0 {
			findings = append(findings, file+" holds no live test: remove it from liveForgeFiles and INTEGRATION_TAGGED_SKIP")
		}
	}
	found := map[string]bool{}
	for file, tests := range testsByFile {
		for _, test := range tests {
			offline := slices.Contains(offlineForgeTests, test)
			live := slices.Contains(liveForgeFiles, file) && !offline
			found[test] = true
			switch skipped := skip.MatchString(test); {
			case skipped && !live:
				findings = append(findings, fmt.Sprintf("the leg's -skip leaves out %s of %s, which needs no forge", test, file))
			case !skipped && live:
				findings = append(findings, fmt.Sprintf("the leg's -skip does not leave out %s of %s: skip it, or add it to offlineForgeTests if it needs no forge", test, file))
			}
		}
	}
	for _, test := range offlineForgeTests {
		if !found[test] {
			findings = append(findings, fmt.Sprintf("offlineForgeTests names %s, which the leg's packages do not hold", test))
		}
	}
	slices.Sort(findings)
	return findings
}

// goTestRun is what one go test command runs.
type goTestRun struct {
	tags, skip string
	pkgs       []string
}

// goTestSwitches are the go test flags that take no value of their own.
var goTestSwitches = []string{"race", "v", "short", "json", "cover", "failfast", "a", "x", "trimpath"}

// recipeGoTest reads the one go test command of an expanded recipe. A skip
// that matches no test stands for a command without -skip.
func recipeGoTest(recipe string) (goTestRun, error) {
	var tests [][]string
	for _, words := range runCommands(recipe) {
		if len(words) > 2 && words[0] == "go" && words[1] == "test" {
			tests = append(tests, words[2:])
		}
	}
	if len(tests) != 1 {
		return goTestRun{}, fmt.Errorf("the recipe runs %d go test commands; want one", len(tests))
	}
	run := goTestRun{skip: "^$"}
	for args := tests[0]; len(args) > 0; args = args[1:] {
		flag, isFlag := strings.CutPrefix(args[0], "-")
		if !isFlag {
			run.pkgs = append(run.pkgs, args[0])
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(flag, "-"), "=")
		if !hasValue && !slices.Contains(goTestSwitches, name) {
			if len(args) < 2 {
				return goTestRun{}, fmt.Errorf("go test -%s has no value", name)
			}
			args = args[1:]
			value = args[0]
		}
		switch name {
		case "tags":
			run.tags = value
		case "skip":
			run.skip = value
		case "run", "list", "args":
			return goTestRun{}, fmt.Errorf("go test -%s %s chooses tests this gate does not compare", name, value)
		}
	}
	return run, nil
}

// integrationTaggedLeg reads what the recipe of unit-pass-integration-tagged
// runs in a makefile.
func integrationTaggedLeg(t *testing.T, makefile string) goTestRun {
	t.Helper()
	run, err := recipeGoTest(makeDryRun(t, makefile, "unit-pass-integration-tagged", "GO_BUILD_TAGS="))
	if err != nil {
		t.Fatalf("unit-pass-integration-tagged: %v", err)
	}
	return run
}

func TestRecipeGoTest(t *testing.T) {
	cases := map[string]struct {
		recipe  string
		want    goTestRun
		wantErr string
	}{
		"a command": {"echo \"go test ./x/\"\nGOMAXPROCS=4 go test -p 2 -race -tags 'a b' -timeout=20m -skip '^A|B$' ./x/ ./y/",
			goTestRun{"a b", "^A|B$", []string{"./x/", "./y/"}}, ""},
		"no -skip":           {"go test ./x/", goTestRun{"", "^$", []string{"./x/"}}, ""},
		"no command":         {"echo 'go test ./x/'", goTestRun{}, "0 go test commands"},
		"two commands":       {"go test ./x/; go test ./y/", goTestRun{}, "2 go test commands"},
		"chosen tests":       {"go test -run TestA ./x/", goTestRun{}, "-run TestA"},
		"flag without value": {"go test ./x/ -skip", goTestRun{}, "-skip has no value"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := recipeGoTest(tc.recipe)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error = %v; want one with %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got.tags != tc.want.tags || got.skip != tc.want.skip || !slices.Equal(got.pkgs, tc.want.pkgs) {
				t.Errorf("run = %+v, error %v; want %+v", got, err, tc.want)
			}
		})
	}
}

// legSkipFindings compares the tests the leg leaves out of its packages with
// the live forge tests.
func legSkipFindings(t *testing.T, leg goTestRun) []string {
	t.Helper()
	skip, err := regexp.Compile(leg.skip)
	if err != nil {
		t.Fatalf("the -skip of unit-pass-integration-tagged: %v", err)
	}
	testsByFile := map[string][]string{}
	for _, p := range leg.pkgs {
		files, err := filepath.Glob(filepath.Join(repoRoot, filepath.FromSlash(p), "*_test.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("list the test files of %s: %d found, error %v", p, len(files), err)
		}
		for _, file := range files {
			rel, err := filepath.Rel(repoRoot, file)
			if err != nil {
				t.Fatal(err)
			}
			rel = filepath.ToSlash(rel)
			for _, m := range testFuncDecl.FindAllStringSubmatch(readFile(t, file), -1) {
				if m[1] != "TestMain" {
					testsByFile[rel] = append(testsByFile[rel], m[1])
				}
			}
		}
	}
	return liveForgeSkipFindings(skip, testsByFile)
}

// TestIntegrationTaggedLegSkipsOnlyLiveForgeTests proves the -skip pattern in
// the leg's recipe leaves out every live forge test of pkg/sdlc and no other
// test of the packages the recipe names (#3438).
func TestIntegrationTaggedLegSkipsOnlyLiveForgeTests(t *testing.T) {
	for _, finding := range legSkipFindings(t, integrationTaggedLeg(t, makefilePath)) {
		t.Error(finding)
	}
}

// TestIntegrationTaggedLegReadsTheRecipe changes the recipe and leaves its
// variables alone: the gate reads the command that runs.
func TestIntegrationTaggedLegReadsTheRecipe(t *testing.T) {
	const skipFlag, pkgsArg = "-skip '$(INTEGRATION_TAGGED_SKIP)'", "$(INTEGRATION_TAGGED_PKGS)\n"
	changed := func(t *testing.T, old, repl string) goTestRun {
		t.Helper()
		makefile := readFile(t, makefilePath)
		if n := strings.Count(makefile, old); n != 1 {
			t.Fatalf("the Makefile holds %q %d times; want once", old, n)
		}
		scratch := filepath.Join(t.TempDir(), "Makefile")
		if err := os.WriteFile(scratch, []byte(strings.Replace(makefile, old, repl, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		return integrationTaggedLeg(t, scratch)
	}
	for name, tc := range map[string]struct{ repl, want string }{
		"every test skipped": {"-skip .", "leaves out TestGitHubLabelName_FitsGitHubsLimit"},
		"a second -skip":     {skipFlag + " -skip=.", "leaves out TestGitHubLabelName_FitsGitHubsLimit"},
		"no test skipped":    {"", "does not leave out TestLive"},
	} {
		t.Run(name, func(t *testing.T) {
			findings := strings.Join(legSkipFindings(t, changed(t, skipFlag, tc.repl)), "\n")
			if !strings.Contains(findings, tc.want) {
				t.Errorf("findings = %q; want one with %q", findings, tc.want)
			}
		})
	}
	t.Run("one package", func(t *testing.T) {
		if got := changed(t, pkgsArg, "./pkg/sdlc/\n").pkgs; !slices.Equal(got, []string{"./pkg/sdlc/"}) {
			t.Errorf("packages = %v; want ./pkg/sdlc/ alone", got)
		}
	})
}

func TestLiveForgeSkipFindings(t *testing.T) {
	const skip = `^TestLive(GitHub)?_`
	tree := func(gitea, github, other []string) map[string][]string {
		return map[string][]string{liveForgeFiles[0]: gitea, liveForgeFiles[1]: github, "pkg/sdlc/other_test.go": other}
	}
	gitea, github := []string{"TestLive_A"}, []string{"TestGitHubLabelName_FitsGitHubsLimit", "TestLiveGitHub_B"}
	cases := map[string]struct {
		skip  string
		tests map[string][]string
		want  string
	}{
		"the live tests only":      {skip, tree(gitea, github, []string{"TestOther"}), ""},
		"the offline test too":     {`^Test(Live(GitHub)?|GitHubLabelName)_`, tree(gitea, github, nil), "leaves out TestGitHubLabelName_FitsGitHubsLimit"},
		"a test of another file":   {skip, tree(gitea, github, []string{"TestLive_Other"}), "leaves out TestLive_Other"},
		"one live suite runs":      {`^TestLive_`, tree(gitea, github, nil), "does not leave out TestLiveGitHub_B"},
		"a new unlisted test":      {skip, tree(gitea, append([]string{"TestNew"}, github...), nil), "does not leave out TestNew"},
		"a file with no live test": {skip, tree(gitea, github[:1], nil), "holds no live test"},
		"the offline test is gone": {skip, tree(gitea, github[1:], nil), "offlineForgeTests names"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := liveForgeSkipFindings(regexp.MustCompile(tc.skip), tc.tests)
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

// makeVar prints a Makefile variable.
func makeVar(t *testing.T, name string) string {
	t.Helper()
	cmd := exec.Command("make", "-s", "--no-print-directory", "print-"+name, "GO_BUILD_TAGS=")
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("make print-%s: %v", name, err)
	}
	return strings.TrimSpace(string(out))
}

func TestNeedsIntegrationTag(t *testing.T) {
	cases := map[string]bool{
		"//go:build integration":                       true,
		"//go:build integration && linux && cgo":       true,
		"//go:build integration && rag":                true,
		"//go:build !integration":                      false,
		"//go:build !integration && rest":              false,
		"//go:build integration || rest":               false,
		"//go:build rag":                               false,
		"//go:build !integration && hashicorpmetrics":  false,
		"//go:build (integration && rag) || desktop":   false,
		"//go:build integration && (rest || rag)":      true,
		"//go:build integration && !race && !windows":  true,
		"//go:build !(integration) || integration_old": false,
	}
	for line, want := range cases {
		expr, err := constraint.Parse(line)
		if err != nil {
			t.Fatalf("parse %q: %v", line, err)
		}
		if got := needsIntegrationTag(expr); got != want {
			t.Errorf("needsIntegrationTag(%q) = %v; want %v", line, got, want)
		}
	}
}

// TestIntegrationTaggedPackagesRunInCI proves every package outside
// test/integration with integration-only tests is run by a CI job, or is
// named with its reason (#3438): unit-pass-integration-tagged (a ci.yml
// unit-pass leg) tests INTEGRATION_TAGGED_PKGS under the integration tag, the
// rest1-2 shard runs cmd/quicbaasd, and docs/testing/ci-coverage.md names every
// such package.
func TestIntegrationTaggedPackagesRunInCI(t *testing.T) {
	pkgs := integrationTaggedPackages(t)
	if len(pkgs) < 5 {
		t.Fatalf("found %d integration-tagged packages outside test/integration (%v); the walk is broken", len(pkgs), pkgs)
	}

	var leg []string
	run := integrationTaggedLeg(t, makefilePath)
	for _, p := range run.pkgs {
		leg = append(leg, strings.TrimSuffix(strings.TrimPrefix(p, "./"), "/"))
	}
	if !slices.Contains(strings.Fields(makeVar(t, "UNIT_PASSES")), "unit-pass-integration-tagged") {
		t.Error("UNIT_PASSES has no unit-pass-integration-tagged leg: no CI job runs INTEGRATION_TAGGED_PKGS")
	}
	tags := strings.Fields(run.tags)
	if !slices.Contains(tags, "integration") || slices.Contains(tags, "!integration") {
		t.Errorf("unit-pass-integration-tagged tests with the tags %v; want integration and no !integration", tags)
	}

	compose := readFile(t, filepath.Join(repoRoot, "test", "integration", "docker-compose.integration.yml"))
	doc := readFile(t, filepath.Join(repoRoot, filepath.FromSlash(ciCoverageDoc)))
	for _, p := range pkgs {
		if !strings.Contains(doc, "`"+p+"`") {
			t.Errorf("%s does not name `%s`, which has integration-only tests", ciCoverageDoc, p)
		}
		inLeg := slices.Contains(leg, p)
		where, outside := integrationTaggedOutsideLeg[p]
		switch {
		case inLeg && outside:
			t.Errorf("%s is in INTEGRATION_TAGGED_PKGS and in integrationTaggedOutsideLeg; want one", p)
		case !inLeg && !outside:
			t.Errorf("%s has integration-only tests that no CI job runs: add it to INTEGRATION_TAGGED_PKGS or, with its reason, to integrationTaggedOutsideLeg and %s", p, ciCoverageDoc)
		case outside && where != "" && !strings.Contains(compose, where):
			t.Errorf("%s: the integration compose command no longer runs %s", p, where)
		}
	}
	for _, p := range leg {
		if !slices.Contains(pkgs, p) {
			t.Errorf("INTEGRATION_TAGGED_PKGS names %s, which holds no integration-only test", p)
		}
	}
	for p := range integrationTaggedOutsideLeg {
		if !slices.Contains(pkgs, p) {
			t.Errorf("integrationTaggedOutsideLeg names %s, which holds no integration-only test", p)
		}
	}
}
