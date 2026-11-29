package buildgates

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// integrationShard is one entry of the integration job's matrix include list.
type integrationShard struct {
	Shard   string `yaml:"shard"`
	Minutes int    `yaml:"minutes"`
}

// TestIntegrationMatrixNamesEveryShard proves the integration job's matrix
// runs exactly the shards test/integration/shard_packages.sh defines, in its
// order, each within the job's former 120-minute ceiling, and that every
// shard names its own compose project and image so the stacks never collide.
func TestIntegrationMatrixNamesEveryShard(t *testing.T) {
	var wf struct {
		Jobs map[string]struct {
			Strategy struct {
				Matrix struct {
					Include []integrationShard `yaml:"include"`
				} `yaml:"matrix"`
			} `yaml:"strategy"`
			Env map[string]string `yaml:"env"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(readCI(t), &wf); err != nil {
		t.Fatalf("parse ci.yml: %v", err)
	}
	job, ok := wf.Jobs["integration"]
	if !ok {
		t.Fatal("ci.yml has no integration job")
	}

	cmd := exec.Command("sh", "test/integration/shard_packages.sh", "--list")
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("shard_packages.sh --list: %v", err)
	}
	want := strings.Fields(string(out))

	var got []string
	for _, e := range job.Strategy.Matrix.Include {
		got = append(got, e.Shard)
		if e.Minutes <= 0 || e.Minutes > 120 {
			t.Errorf("shard %q has minutes %d; want 1 to 120", e.Shard, e.Minutes)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("integration matrix shards = %v; want %v (shard_packages.sh --list)", got, want)
	}

	for _, k := range []string{"IT_PROJECT", "IT_IMAGE"} {
		if !strings.Contains(job.Env[k], "matrix.shard") {
			t.Errorf("integration job's %s (%q) does not contain matrix.shard; the shards' stacks would collide", k, job.Env[k])
		}
	}
}
