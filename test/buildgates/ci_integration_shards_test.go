package buildgates

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// integrationShard is one entry of the integration-shards job's IT_SHARDS
// table, from which the integration job's matrix include list is built.
type integrationShard struct {
	Shard   string `yaml:"shard"`
	Minutes int    `yaml:"minutes"`
}

// integrationMatrixExpr is the integration job's matrix (#3518): the
// IT_SHARDS entries integration-shards selected.
const integrationMatrixExpr = "${{ fromJSON(needs.integration-shards.outputs.matrix) }}"

// integrationShards returns the integration-shards job's IT_SHARDS table
// (#3518) and the env of the integration job, whose matrix it feeds.
func integrationShards(t *testing.T) ([]integrationShard, map[string]string) {
	t.Helper()
	type ciJob struct {
		Strategy struct {
			Matrix any `yaml:"matrix"`
		} `yaml:"strategy"`
		Env map[string]string `yaml:"env"`
	}
	var wf struct {
		Jobs map[string]ciJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(readCI(t), &wf); err != nil {
		t.Fatalf("parse ci.yml: %v", err)
	}
	job, ok := wf.Jobs["integration"]
	if !ok {
		t.Fatal("ci.yml has no integration job")
	}
	if m, _ := job.Strategy.Matrix.(string); m != integrationMatrixExpr {
		t.Errorf("integration job's matrix is %v; want %s", job.Strategy.Matrix, integrationMatrixExpr)
	}
	sel, ok := wf.Jobs["integration-shards"]
	if !ok {
		t.Fatal("ci.yml has no integration-shards job")
	}
	var shards []integrationShard
	if err := yaml.Unmarshal([]byte(sel.Env["IT_SHARDS"]), &shards); err != nil {
		t.Fatalf("parse integration-shards' IT_SHARDS: %v", err)
	}
	return shards, job.Env
}

// TestIntegrationMatrixNamesEveryShard proves the integration-shards job's
// IT_SHARDS table, the integration job's matrix, names exactly the shards
// test/integration/shard_packages.sh defines, in its order, each within the
// job's former 120-minute ceiling, and that every shard names its own compose
// project and image so the stacks never collide.
func TestIntegrationMatrixNamesEveryShard(t *testing.T) {
	shards, env := integrationShards(t)

	cmd := exec.Command("sh", "test/integration/shard_packages.sh", "--list")
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("shard_packages.sh --list: %v", err)
	}
	want := strings.Fields(string(out))

	var got []string
	for _, e := range shards {
		got = append(got, e.Shard)
		if e.Minutes <= 0 || e.Minutes > 120 {
			t.Errorf("shard %q has minutes %d; want 1 to 120", e.Shard, e.Minutes)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("integration-shards' IT_SHARDS shards = %v; want %v (shard_packages.sh --list)", got, want)
	}

	// The Makefile's host-side run id is per shard through
	// QUICBAAS_TEST_SHARD (TestIntegrationShardsGetTheirOwnRunID).
	if v, ok := env["RUN_ID"]; ok && !strings.Contains(v, "matrix.shard") {
		t.Errorf("integration job's RUN_ID (%q) does not contain matrix.shard; the shards' host files would collide", v)
	}
	for _, k := range []string{"IT_PROJECT", "IT_IMAGE"} {
		if !strings.Contains(env[k], "matrix.shard") {
			t.Errorf("integration job's %s (%q) does not contain matrix.shard; the shards' stacks would collide", k, env[k])
		}
	}
}

// TestIntegrationShardsGetNinetyMinutes checks that every integration shard
// has the same 90-minute limit (#3173): iam at 60 minutes was cancelled on a
// loaded self-hosted runner.
func TestIntegrationShardsGetNinetyMinutes(t *testing.T) {
	shards, _ := integrationShards(t)
	if len(shards) == 0 {
		t.Fatal("integration-shards' IT_SHARDS names no shard")
	}
	for _, e := range shards {
		if e.Minutes != 90 {
			t.Errorf("shard %q has minutes %d; want 90 (#3173)", e.Shard, e.Minutes)
		}
	}
}

// TestIntegrationShardsGetTheirOwnRunID checks that the Makefile's CI run id
// differs per integration shard. The shards share GITHUB_JOB and may share a
// host, and the run id names host-side files (/tmp/quicbaas-<id>-*: the module
// credential file, the go.mod backups) that one shard must not clear under
// another.
func TestIntegrationShardsGetTheirOwnRunID(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	runID := func(shard string) string {
		t.Helper()
		cmd := exec.Command("make", "-s", "--no-print-directory",
			"--eval", "buildgates-run-id: ; @echo $(RUN_ID_SLUG)", "buildgates-run-id",
			"RUN_ID_FILE="+filepath.Join(t.TempDir(), "run-id"),
			"QUICBAAS_TEST_SHARD="+shard)
		cmd.Dir = repoRoot
		cmd.Env = append(os.Environ(), "RUN_ID=", "GITHUB_RUN_ID=42", "GITHUB_RUN_ATTEMPT=1", "GITHUB_JOB=integration")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make (shard %q): %v\n%s", shard, err, out)
		}
		lines := strings.Fields(string(out))
		if len(lines) == 0 {
			t.Fatalf("make (shard %q) printed no run id", shard)
		}
		return lines[len(lines)-1]
	}

	if got, want := runID(""), "42-1-integration"; got != want {
		t.Errorf("unsharded run id = %q; want %q", got, want)
	}
	list := exec.Command("sh", "test/integration/shard_packages.sh", "--list")
	list.Dir = repoRoot
	out, err := list.Output()
	if err != nil {
		t.Fatalf("shard_packages.sh --list: %v", err)
	}
	shards := strings.Fields(string(out))
	if len(shards) == 0 {
		t.Fatal("shard_packages.sh --list printed no shard")
	}
	seen := map[string]string{}
	for _, shard := range shards {
		id := runID(shard)
		if want := "42-1-integration-" + shard; id != want {
			t.Errorf("shard %s run id = %q; want %q", shard, id, want)
		}
		if other, ok := seen[id]; ok {
			t.Errorf("shards %s and %s share run id %q", other, shard, id)
		}
		seen[id] = shard
	}
}

// TestIntegrationShardPipelineKeepsNewlines guards the integration-test
// service's shard pipeline. Compose splits `command:` with shell-word rules,
// and inside double quotes `\n` loses its backslash, so `printf '%s\n'`
// reaches bash as `printf '%sn'`: every package on one unterminated line, and
// every shard selects nothing. The command must write `\\n`, like its
// BASE_TAGS line.
func TestIntegrationShardPipelineKeepsNewlines(t *testing.T) {
	compose, err := os.ReadFile(filepath.Join(repoRoot, "test/integration/docker-compose.integration.yml"))
	if err != nil {
		t.Fatalf("read docker-compose.integration.yml: %v", err)
	}
	singleBackslashN := regexp.MustCompile(`(^|[^\\])\\n`)
	found := false
	for i, line := range strings.Split(string(compose), "\n") {
		if !strings.Contains(line, "shard_packages.sh") || !strings.Contains(line, "printf") {
			continue
		}
		found = true
		if singleBackslashN.MatchString(line) {
			t.Errorf("docker-compose.integration.yml:%d: the shard pipeline writes a single-backslash \\n, which compose turns into n; write \\\\n:\n%s", i+1, strings.TrimSpace(line))
		}
		if !strings.Contains(line, `printf '%s\\n'`) {
			t.Errorf("docker-compose.integration.yml:%d: the shard pipeline's printf format is not '%%s\\\\n':\n%s", i+1, strings.TrimSpace(line))
		}
	}
	if !found {
		t.Fatal("docker-compose.integration.yml has no printf line piping into shard_packages.sh")
	}
}
