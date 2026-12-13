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
			Name  string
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
			If    string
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

	job := revert.Jobs["revert"]
	for _, condition := range []string{
		"github.server_url != 'https://github.com'",
		"github.event.workflow_run.event == 'push'",
		"github.event.workflow_run.conclusion == 'failure'",
		"github.event.workflow_run.head_branch == 'main'",
	} {
		if !strings.Contains(job.If, condition) {
			t.Errorf("revert job is missing condition %q", condition)
		}
	}
	for _, step := range job.Steps {
		if pattern := step.Env["REVERT_STEPS"]; pattern != "" {
			wantContext := ci.Name + " / " + ci.Jobs["ci-gate"].Name + " (push)"
			if got := step.Env["GATE_CONTEXT"]; got != wantContext {
				t.Errorf("revert GATE_CONTEXT = %q, want %q", got, wantContext)
			}
			if strings.TrimSpace(step.Run) == "" {
				t.Fatal("revert step has no script")
			}
			cmd := exec.Command("bash", "-n")
			cmd.Stdin = strings.NewReader(step.Run)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("invalid revert script: %v\n%s", err, out)
			}
			re := regexp.MustCompile(pattern)
			for job, names := range map[string][]string{
				"lint":        {"make lint-core", "Assert every build tag selects code"},
				"image":       {"make build", "make test-sdk-ts test-frontend test-sdk-js"},
				"unit":        {"make coverage-shard"},
				"coverage":    {"make coverage-merge (the threshold)"},
				"unit-pass":   {"make ${{ matrix.pass }}"},
				"preflight":   {"No direct go-objstore import outside the storage seam"},
				"lint-gates":  {"make lint-gates"},
				"integration": {"make integration-test (integration image)"},
			} {
				for _, name := range names {
					if !slices.ContainsFunc(ci.Jobs[job].Steps, func(step struct{ Name string }) bool { return step.Name == name }) {
						t.Errorf("CI job %s has no step %q", job, name)
					} else if !re.MatchString(name) {
						t.Errorf("REVERT_STEPS misses %s step %q", job, name)
					}
				}
			}
			for _, name := range []string{"Checkout", "Build the integration image once", "make security", "make deps-check", "Trivy image"} {
				if re.MatchString(name) {
					t.Errorf("REVERT_STEPS matches %q", name)
				}
			}
			return
		}
	}
	t.Fatal("revert job has no REVERT_STEPS")
}

