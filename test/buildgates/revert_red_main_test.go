package buildgates

import (
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestRevertRedMainFollowsCI(t *testing.T) {
	var ci struct {
		Name string
		Jobs map[string]struct {
			Steps []struct{ Name string }
		}
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, ".github", "workflows", "ci.yml")), &ci); err != nil {
		t.Fatal(err)
	}

	var revert struct {
		On struct {
			WorkflowRun struct {
				Workflows []string
				Types     []string
			} `yaml:"workflow_run"`
		}
		Jobs map[string]struct {
			Steps []struct {
				Env map[string]string
				Run string
			}
		}
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, ".github", "workflows", "revert-red-main.yml")), &revert); err != nil {
		t.Fatal(err)
	}
	if trigger := revert.On.WorkflowRun; !slices.Equal(trigger.Workflows, []string{ci.Name}) ||
		!slices.Equal(trigger.Types, []string{"completed"}) {
		t.Fatalf("revert trigger = %+v, want completed %q runs", trigger, ci.Name)
	}

	var pattern string
	for _, step := range revert.Jobs["revert"].Steps {
		if step.Env["REVERT_STEPS"] != "" {
			pattern = step.Env["REVERT_STEPS"]
			if strings.TrimSpace(step.Run) == "" {
				t.Fatal("revert step has no script")
			}
			cmd := exec.Command("bash", "-n")
			cmd.Stdin = strings.NewReader(step.Run)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("parse revert script: %v\n%s", err, out)
			}
		}
	}
	if pattern == "" {
		t.Fatal("revert job has no REVERT_STEPS")
	}
	steps, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatal(err)
	}

	for job, wantSteps := range map[string][]string{
		"lint":        {"make lint-core", "Assert every build tag selects code"},
		"image":       {"make build", "make test-sdk-ts test-frontend test-sdk-js"},
		"unit":        {"make coverage-shard"},
		"coverage":    {"make coverage-merge (the threshold)"},
		"unit-pass":   {"make ${{ matrix.pass }}"},
		"lint-gates":  {"make lint-gates"},
		"integration": {"make integration-test (integration image)"},
	} {
		for _, want := range wantSteps {
			if !slices.ContainsFunc(ci.Jobs[job].Steps, func(step struct{ Name string }) bool { return step.Name == want }) {
				t.Errorf("CI job %s has no step %q", job, want)
			} else if !steps.MatchString(want) {
				t.Errorf("REVERT_STEPS misses %s step %q", job, want)
			}
		}
	}
	for _, name := range []string{"Checkout", "Build the integration image once", "make security", "make deps-check", "Trivy image"} {
		if steps.MatchString(name) {
			t.Errorf("REVERT_STEPS matches %q", name)
		}
	}
}
