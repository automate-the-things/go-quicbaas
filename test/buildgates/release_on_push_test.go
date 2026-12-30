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
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// #3846: every push to main whose CI run passes publishes an -alpha
// pre-release. release-on-push.yml tags the tested commit with the next
// -alpha version and dispatches release.yml for that tag.

const (
	releaseOnPushPath = ".github/workflows/release-on-push.yml"
	releaseOnPushJob  = "tag-and-dispatch"
	releaseOnPushHead = "${{ github.event.workflow_run.head_sha }}"
)

type releaseOnPushStep struct {
	ID   string            `yaml:"id"`
	If   string            `yaml:"if"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
	Env  map[string]string `yaml:"env"`
}

type releaseOnPushJobSpec struct {
	If          string              `yaml:"if"`
	Permissions any                 `yaml:"permissions"`
	Steps       []releaseOnPushStep `yaml:"steps"`
}

type releaseOnPushWorkflow struct {
	On          map[string]any `yaml:"on"`
	Permissions any            `yaml:"permissions"`
	Concurrency struct {
		Group            string `yaml:"group"`
		CancelInProgress any    `yaml:"cancel-in-progress"`
	} `yaml:"concurrency"`
	Jobs map[string]releaseOnPushJobSpec `yaml:"jobs"`
}

// releaseOnPushStrings returns a YAML sequence of strings, or nil.
func releaseOnPushStrings(v any) []string {
	seq, _ := v.([]any)
	var out []string
	for _, e := range seq {
		s, _ := e.(string)
		out = append(out, s)
	}
	return out
}

// releaseOnPushKeys returns a mapping's keys, sorted.
func releaseOnPushKeys(m map[string]any) []string {
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// releaseOnPushProblems lists what keeps release-on-push.yml from tagging
// each green push to main exactly once with the next -alpha version and
// dispatching its release.
func releaseOnPushProblems(raw []byte) []string {
	var wf releaseOnPushWorkflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return []string{"parse: " + err.Error()}
	}
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if keys := releaseOnPushKeys(wf.On); !slices.Equal(keys, []string{"workflow_run"}) {
		add("on names %q, want only workflow_run", keys)
	}
	run, _ := wf.On["workflow_run"].(map[string]any)
	for _, f := range []struct{ key, want string }{
		{"workflows", "CI"},
		{"types", "completed"},
		{"branches", "main"},
	} {
		if got := releaseOnPushStrings(run[f.key]); !slices.Equal(got, []string{f.want}) {
			add("on.workflow_run.%s = %q, want [%s]", f.key, got, f.want)
		}
	}

	if top, ok := wf.Permissions.(map[string]any); !ok || len(top) != 0 {
		add("top-level permissions are not {}")
	}
	if wf.Concurrency.Group != "release-on-push" {
		add("concurrency group = %q, want release-on-push", wf.Concurrency.Group)
	}
	if cancel, ok := wf.Concurrency.CancelInProgress.(bool); !ok || cancel {
		add("concurrency cancel-in-progress is not false")
	}

	if keys := slices.Sorted(func(yield func(string) bool) {
		for k := range wf.Jobs {
			if !yield(k) {
				return
			}
		}
	}); !slices.Equal(keys, []string{releaseOnPushJob}) {
		add("jobs are %q, want only %s", keys, releaseOnPushJob)
	}
	job, ok := wf.Jobs[releaseOnPushJob]
	if !ok {
		return append(problems, "no "+releaseOnPushJob+" job")
	}
	if !strings.Contains(job.If, "github.event.workflow_run.conclusion == 'success'") ||
		!strings.Contains(job.If, "github.event.workflow_run.event == 'push'") {
		add("job if %q does not require a successful CI run on a push", job.If)
	}
	if perms, ok := job.Permissions.(map[string]any); !ok || len(perms) != 2 || perms["contents"] != "write" || perms["actions"] != "write" {
		add("job permissions are not exactly contents: write and actions: write")
	}

	var checkout, tag, dispatch bool
	for _, st := range job.Steps {
		if st.Uses != "" && !pinnedAction.MatchString(st.Uses) {
			add("uses %s: not pinned by commit SHA", st.Uses)
		}
		if strings.HasPrefix(st.Uses, "actions/checkout@") && st.With["ref"] == releaseOnPushHead && st.With["fetch-depth"] == "0" {
			checkout = true
		}
		if st.ID == "tag" {
			tag = true
			if st.Env["HEAD_SHA"] != releaseOnPushHead {
				add("the tag step's HEAD_SHA is not the CI run's head_sha")
			}
			for _, w := range []struct{ text, problem string }{
				{`before=$(git rev-parse --verify -q "$HEAD_SHA^1") || before=`, "does not compare the commit with its first parent"},
				{`docs=$(EVENT=push REF=refs/heads/main BEFORE="$before" sh scripts/docs-only.sh)`, "does not ask scripts/docs-only.sh about the commit"},
				{`git tag --points-at "$HEAD_SHA" --list 'v*'`, "does not skip a commit that already carries a v* tag"},
				{`git -c versionsort.suffix=- tag --list 'v*' --sort=-v:refname | head -1`, "does not take the highest v* tag"},
				{`.$((10#${BASH_REMATCH[3]} + 1))-alpha"`, "does not bump PATCH and append -alpha"},
				{`git push --atomic origin "${refs[@]}"`, "does not push the tags atomically"},
			} {
				if !strings.Contains(st.Run, w.text) {
					add("the tag step %s", w.problem)
				}
			}
			if strings.Contains(st.Run, "--force") || strings.Contains(st.Run, "git push -f") || strings.Contains(st.Run, `"+refs/`) {
				add("the tag step forces the tag push")
			}
		}
		if strings.TrimSpace(st.Run) == `gh workflow run release.yml --ref "$NEXT"` &&
			st.Env["NEXT"] == "${{ steps.tag.outputs.next }}" && st.If == "steps.tag.outputs.next != ''" {
			dispatch = true
		}
	}
	if !checkout {
		add("no checkout step fetches the full history of the CI run's head_sha")
	}
	if !tag {
		add("no step with id tag")
	}
	if !dispatch {
		add("no step dispatches release.yml for the pushed tag")
	}
	return problems
}

func readReleaseOnPush(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, releaseOnPushPath))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestReleaseOnPushTagsEachGreenPushToMain(t *testing.T) {
	for _, p := range releaseOnPushProblems(readReleaseOnPush(t)) {
		t.Error(p)
	}
}

func TestReleaseOnPushProblemsCatchesRegressions(t *testing.T) {
	raw := string(readReleaseOnPush(t))
	mutations := []struct {
		name, old, new, want string
	}{
		{"another trigger", "on:\n  workflow_run:\n", "on:\n  push:\n    branches: [main]\n  workflow_run:\n", "want only workflow_run"},
		{"another workflow", "workflows: [CI]", "workflows: [Release]", "workflow_run.workflows"},
		{"any branch", "    branches: [main]\n", "", "workflow_run.branches"},
		{"failed runs too", "github.event.workflow_run.conclusion == 'success' && ", "", "successful CI run on a push"},
		{"pull request runs too", " && github.event.workflow_run.event == 'push'", "", "successful CI run on a push"},
		{"cancels in progress", "cancel-in-progress: false", "cancel-in-progress: true", "cancel-in-progress is not false"},
		{"shared group", "group: release-on-push", "group: release", "concurrency group"},
		{"extra permission", "      actions: write\n", "      actions: write\n      packages: write\n", "job permissions"},
		{"top-level write", "permissions: {}", "permissions: write-all", "top-level permissions"},
		{"unpinned checkout", "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1", "actions/checkout@v7", "not pinned"},
		{"shallow checkout", "fetch-depth: 0", "fetch-depth: 1", "full history"},
		{"tags a docs-only commit", `sh scripts/docs-only.sh)`, `echo docs_push=false)`, "scripts/docs-only.sh"},
		{"tags a tagged commit", `git tag --points-at "$HEAD_SHA" --list 'v*'`, "true", "already carries a v* tag"},
		{"no -alpha suffix", ` + 1))-alpha"`, ` + 1))"`, "append -alpha"},
		{"forced push", "git push --atomic origin", "git push --force --atomic origin", "forces the tag push"},
		{"no dispatch", `run: gh workflow run release.yml --ref "$NEXT"`, `run: echo "$NEXT"`, "dispatches release.yml"},
	}
	for _, m := range mutations {
		t.Run(m.name, func(t *testing.T) {
			if !strings.Contains(raw, m.old) {
				t.Fatalf("release-on-push.yml no longer contains %q", m.old)
			}
			var hit bool
			for _, p := range releaseOnPushProblems([]byte(strings.Replace(raw, m.old, m.new, 1))) {
				hit = hit || strings.Contains(p, m.want)
			}
			if !hit {
				t.Errorf("mutation not caught: want a problem containing %q", m.want)
			}
		})
	}
}

// TestReleaseOnPushTagsNoDocsOnlyCommit runs the tag step in a clone of a
// throwaway repository. The green CI run of a documentation-only commit
// tested no code, so the step tags nothing for it; a code commit, a code file
// moved into docs/ and a commit with no parent are tagged (#4279).
func TestReleaseOnPushTagsNoDocsOnlyCommit(t *testing.T) {
	var wf releaseOnPushWorkflow
	if err := yaml.Unmarshal(readReleaseOnPush(t), &wf); err != nil {
		t.Fatal(err)
	}
	var step releaseOnPushStep
	for _, st := range wf.Jobs[releaseOnPushJob].Steps {
		if st.ID == "tag" {
			step = st
		}
	}
	filter := readFile(t, docsOnlyScript)
	const tagged = "next=v0.1.1-alpha\n"
	cases := []struct {
		name   string
		change docsOnlyChange
		// root pushes the base commit, which has no parent.
		root bool
		want string
	}{
		{name: "documentation only", change: docsOnlyChange{write: []string{"docs/x.md", "README.md"}}, want: "next=\n"},
		{name: "code", change: docsOnlyChange{write: []string{"main.go"}}, want: tagged},
		{name: "code and documentation", change: docsOnlyChange{write: []string{"docs/x.md", "main.go"}}, want: tagged},
		{name: "code moved into docs", change: docsOnlyChange{base: []string{"main.go"}, moves: [][2]string{{"main.go", "docs/main.go"}}}, want: tagged},
		{name: "a commit with no parent", root: true, want: "next=v0.0.1-alpha\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, base := commitChange(t, tc.change)
			head := runGit(t, dir, "rev-parse", "HEAD")
			if tc.root {
				head = base
				runGit(t, dir, "checkout", "-q", base)
			} else {
				runGit(t, dir, "tag", "v0.1.0-alpha", base)
			}
			// The step reads the script from the checkout, untracked here so
			// that it is no part of the commit under test.
			writeRepoFile(t, dir, "scripts/docs-only.sh", filter)
			origin := t.TempDir()
			runGit(t, origin, "init", "-q", "--bare")
			runGit(t, dir, "remote", "add", "origin", origin)

			output := filepath.Join(t.TempDir(), "output")
			cmd := exec.Command("bash", "-e", "-c", step.Run)
			cmd.Dir = dir
			cmd.Env = append(gitEnv(dir), "HEAD_SHA="+head, "GITHUB_OUTPUT="+output, "SUBMODULE_TAGS="+step.Env["SUBMODULE_TAGS"])
			log, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("the tag step failed: %v\n%s", err, log)
			}
			if got := readFile(t, output); got != tc.want {
				t.Errorf("step output = %q, want %q\n%s", got, tc.want, log)
			}
			var want string
			if next := strings.TrimSpace(strings.TrimPrefix(tc.want, "next=")); next != "" {
				want = step.Env["SUBMODULE_TAGS"] + "/" + next + "\n" + next
			}
			if got := runGit(t, origin, "tag", "--list"); got != want {
				t.Errorf("tags pushed = %q, want %q\n%s", got, want, log)
			}
		})
	}
}

// TestReleaseRunsOnDispatch pins the trigger release-on-push.yml uses: a
// tag pushed with the workflow token starts no workflow, so release.yml is
// dispatched for the tag and still runs on a pushed v* tag.
func TestReleaseRunsOnDispatch(t *testing.T) {
	var wf struct {
		On   map[string]any        `yaml:"on"`
		Jobs map[string]releaseJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(readRelease(t), &wf); err != nil {
		t.Fatal(err)
	}
	for _, trigger := range []string{"push", "workflow_dispatch"} {
		if _, ok := wf.On[trigger]; !ok {
			t.Errorf("release.yml has no %s trigger", trigger)
		}
	}
	var refused bool
	for _, st := range wf.Jobs["create-release"].Steps {
		if st.ID == "get_version" {
			refused = strings.Contains(st.Run, "refs/tags/v*) ;;") && strings.Contains(st.Run, "VERSION=${GITHUB_REF#refs/tags/v}")
		}
	}
	if !refused {
		t.Error("create-release's get_version step does not refuse a ref that is not a v* tag before reading the version from it")
	}
}

// TestReleaseOnPushTagsTheMakefilesSubmodules keeps the workflow's
// SUBMODULE_TAGS equal to the Makefile's, so a release tags every nested
// module make release-alpha tags.
func TestReleaseOnPushTagsTheMakefilesSubmodules(t *testing.T) {
	m := regexp.MustCompile(`(?m)^SUBMODULE_TAGS := (.*)$`).FindStringSubmatch(readFile(t, filepath.Join(repoRoot, "Makefile")))
	if m == nil {
		t.Fatal("Makefile sets no SUBMODULE_TAGS")
	}
	var wf releaseOnPushWorkflow
	if err := yaml.Unmarshal(readReleaseOnPush(t), &wf); err != nil {
		t.Fatal(err)
	}
	var got string
	for _, st := range wf.Jobs[releaseOnPushJob].Steps {
		if st.ID == "tag" {
			got = st.Env["SUBMODULE_TAGS"]
		}
	}
	if !slices.Equal(strings.Fields(got), strings.Fields(m[1])) {
		t.Errorf("the tag step's SUBMODULE_TAGS = %q, want the Makefile's %q", got, m[1])
	}
}

// TestReleaseOnPushIsInTheActionlintGate pins release-on-push.yml in make
// actionlint.
func TestReleaseOnPushIsInTheActionlintGate(t *testing.T) {
	m := regexp.MustCompile(`(?m)^ACTIONLINT_FILES \?= (.*)$`).FindStringSubmatch(readFile(t, filepath.Join(repoRoot, "Makefile")))
	if m == nil {
		t.Fatal("Makefile sets no ACTIONLINT_FILES")
	}
	if !slices.Contains(strings.Fields(m[1]), releaseOnPushPath) {
		t.Errorf("ACTIONLINT_FILES = %q, want it to name %s", m[1], releaseOnPushPath)
	}
}
