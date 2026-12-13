package buildgates

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestSignaturesUsesTheBaseWorkflowAndRegistry(t *testing.T) {
	var workflow struct {
		On map[string]struct {
			Branches []string
			Types    []string
		}
		Permissions map[string]string
		Jobs        map[string]struct {
			Permissions map[string]string
			Steps       []struct {
				With map[string]string
				Run  string
			}
		}
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, ".github", "workflows", "signatures.yml")), &workflow); err != nil {
		t.Fatal(err)
	}
	pr := workflow.On["pull_request_target"]
	if len(workflow.On) != 2 || !slices.Equal(pr.Branches, []string{"main"}) ||
		!slices.Equal(workflow.On["push"].Branches, []string{"main"}) ||
		!slices.Contains(pr.Types, "synchronize") {
		t.Fatalf("unexpected signature triggers: %+v", workflow.On)
	}
	job := workflow.Jobs["signatures"]
	for _, permissions := range []map[string]string{workflow.Permissions, job.Permissions} {
		if len(permissions) != 1 || permissions["contents"] != "read" {
			t.Errorf("unexpected signature permissions: %v", permissions)
		}
	}
	if len(job.Steps) != 2 {
		t.Fatalf("expected a base checkout and signature verification, got %d steps", len(job.Steps))
	}
	checkout := job.Steps[0].With
	if checkout["persist-credentials"] != "false" ||
		checkout["ref"] != "${{ github.event_name == 'push' && github.sha || github.event.pull_request.base.ref }}" {
		t.Errorf("unexpected signature checkout settings: %v", checkout)
	}
	script := job.Steps[1].Run
	for _, fragment := range []string{".github/allowed_signers", "g verify-commit", "gpg.ssh.allowedSignersFile"} {
		if !strings.Contains(script, fragment) {
			t.Errorf("signature verifier does not contain %q", fragment)
		}
	}
	cmd := exec.Command("bash", "-n")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("invalid signature script: %v\n%s", err, out)
	}
	if strings.TrimSpace(readRepoFile(t, ".github", "allowed_signers")) == "" {
		t.Fatal("empty signer registry")
	}
}
