package buildgates

import (
	"regexp"
	"strconv"
	"testing"

	"gopkg.in/yaml.v3"
)

// integrationMaxParallelExpr is the integration job's max-parallel (#4163):
// on self-hosted runners the number of runners that take the shards, four
// when the variable gives no number, and eighteen on GitHub-hosted runners.
const integrationMaxParallelExpr = `${{ (github.server_url != 'https://github.com' || needs.preflight.outputs.runner_docker != '"ubuntu-latest"') && (vars.CI_SELF_HOSTED_BIGDISK_DOCKER > 0 && fromJSON(vars.CI_SELF_HOSTED_BIGDISK_DOCKER) || 4) || 18 }}`

// integrationMaxParallel returns the integration job's
// strategy.max-parallel as ci.yml writes it.
func integrationMaxParallel(t *testing.T) string {
	t.Helper()
	var wf struct {
		Jobs map[string]struct {
			Strategy struct {
				MaxParallel string `yaml:"max-parallel"`
			} `yaml:"strategy"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(readCI(t), &wf); err != nil {
		t.Fatalf("parse ci.yml: %v", err)
	}
	job, ok := wf.Jobs["integration"]
	if !ok {
		t.Fatal("ci.yml has no integration job")
	}
	return job.Strategy.MaxParallel
}

// TestIntegrationParallelFollowsTheRunnerCount checks that the integration
// job runs as many shards at once as there are self-hosted runners for them.
func TestIntegrationParallelFollowsTheRunnerCount(t *testing.T) {
	if got := integrationMaxParallel(t); got != integrationMaxParallelExpr {
		t.Errorf("integration job's max-parallel is\n%s\nwant\n%s", got, integrationMaxParallelExpr)
	}
}

// TestIntegrationParallelHostedLimitCoversEveryShard checks that the limit on
// GitHub-hosted runners, the expression's last number, is not below the number
// of shards in IT_SHARDS, so no hosted shard waits for another.
func TestIntegrationParallelHostedLimitCoversEveryShard(t *testing.T) {
	expr := integrationMaxParallel(t)
	m := regexp.MustCompile(`\|\| (\d+) \}\}$`).FindStringSubmatch(expr)
	if m == nil {
		t.Fatalf("integration job's max-parallel does not end in a hosted limit: %s", expr)
	}
	limit, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("parse the hosted limit %q: %v", m[1], err)
	}
	shards, _ := integrationShards(t)
	if len(shards) == 0 {
		t.Fatal("integration-shards' IT_SHARDS names no shard")
	}
	if limit < len(shards) {
		t.Errorf("the hosted max-parallel is %d for %d shards in IT_SHARDS; raise it", limit, len(shards))
	}
}
