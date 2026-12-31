package buildgates

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// #3437: the lint, build and race Go caches were never saved, because each
// was larger than the one bound they shared, and the unit-pass cache came
// from the leg that compiles the least.

// goCacheSaves is each job that saves a hosted Go cache: its class, its bound
// in MB (uncompressed), and the matrix leg that saves ("" when the job has no
// matrix).
var goCacheSaves = []struct {
	job, class, maxMB, leg string
}{
	{"lint", "lint", "6000", ""},
	{"image", "build", "4000", ""},
	{"unit", "race", "2500", "strategy.job-index == 0"},
	{"unit-pass", "tag-passes", "4000", "matrix.pass == 'unit-pass-standard'"},
}

// goCacheReaders is each job that restores the lint class and never saves.
var goCacheReaders = []string{"lint-secure-analyzer", "lint-vet", "lint-gates"}

// goCacheStep returns the step of job whose key is value, or nil.
func goCacheStep(job *yaml.Node, key, value string) *yaml.Node {
	steps := mapValue(job, "steps")
	if steps == nil {
		return nil
	}
	for _, s := range steps.Content {
		if v := mapValue(s, key); v != nil && v.Value == value {
			return s
		}
	}
	return nil
}

// goCacheProblems checks the class, the bound and the saving leg of every
// hosted Go cache of ci.
func goCacheProblems(ci []byte) []string {
	const saveStep = "Save the hosted Go cache (v1.85.0)"
	var problems []string
	value := func(n *yaml.Node) string {
		if n == nil {
			return ""
		}
		return n.Value
	}
	class := func(job *yaml.Node) string {
		return value(mapValue(mapValue(goCacheStep(job, "id", "gocache"), "env"), "GO_CACHE_JOB"))
	}
	for _, c := range goCacheSaves {
		job := ciJobNode(ci, c.job)
		if got := class(job); got != c.class {
			problems = append(problems, fmt.Sprintf("%s has cache class %q, want %q", c.job, got, c.class))
		}
		bound := goCacheStep(job, "id", "gobound")
		if got := value(mapValue(mapValue(bound, "env"), "CI_GO_CACHE_MAX_MB")); got != c.maxMB {
			problems = append(problems, fmt.Sprintf("%s bounds its cache at %q MB, want %q", c.job, got, c.maxMB))
		}
		save := goCacheStep(job, "name", saveStep)
		if save == nil {
			problems = append(problems, fmt.Sprintf("%s has no step %q", c.job, saveStep))
		}
		for _, s := range []struct {
			name string
			step *yaml.Node
		}{{"bound", bound}, {"save", save}} {
			if cond := value(mapValue(s.step, "if")); !strings.Contains(cond, c.leg) {
				problems = append(problems, fmt.Sprintf("the %s step of %s does not run on %q: %s", s.name, c.job, c.leg, cond))
			}
		}
	}
	for _, name := range goCacheReaders {
		job := ciJobNode(ci, name)
		if got := class(job); got != "lint" {
			problems = append(problems, fmt.Sprintf("%s has cache class %q, want \"lint\"", name, got))
		}
		if goCacheStep(job, "name", saveStep) != nil {
			problems = append(problems, name+" saves the lint cache; the lint job does")
		}
	}
	return problems
}

func TestHostedGoCachesAreSaved(t *testing.T) {
	for _, p := range goCacheProblems([]byte(readFile(t, ciWorkflowPath))) {
		t.Error(p)
	}
}

func TestHostedGoCachesAreSaved_Mutations(t *testing.T) {
	body := readFile(t, ciWorkflowPath)
	for _, c := range []struct {
		name, old, repl, want string
	}{
		{"lint bound lowered", "CI_GO_CACHE_MAX_MB: 6000", "CI_GO_CACHE_MAX_MB: 1200", "lint bounds its cache"},
		{"checks leg saves", "matrix.pass == 'unit-pass-standard' }}", "strategy.job-index == 0 }}", "the bound step of unit-pass"},
		{"class renamed", "GO_CACHE_JOB: tag-passes", "GO_CACHE_JOB: passes", "unit-pass has cache class"},
	} {
		t.Run(c.name, func(t *testing.T) {
			mutated := strings.Replace(body, c.old, c.repl, 1)
			if mutated == body {
				t.Fatal("the mutation changed nothing")
			}
			p := goCacheProblems([]byte(mutated))
			if !slices.ContainsFunc(p, func(s string) bool { return strings.Contains(s, c.want) }) {
				t.Fatalf("want a problem containing %q, got %v", c.want, p)
			}
		})
	}
}

// TestReleaseBuildsLeaveTheActionsCacheAlone keeps the release image builds
// out of the repository's Actions cache: a tag's entries are unreadable to
// every other ref, and they evict the Go caches main saves.
func TestReleaseBuildsLeaveTheActionsCacheAlone(t *testing.T) {
	if strings.Contains(readFile(t, filepath.Join(repoRoot, releaseWorkflowPath)), "type=gha") {
		t.Error("release.yml reads or writes the Actions cache (type=gha)")
	}
}
