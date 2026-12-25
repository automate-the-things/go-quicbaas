package buildgates

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"testing"

	"gopkg.in/yaml.v3"
)

// integrationMaxParallelRE reads the integration job's max-parallel (#4163).
// Its groups are the self-hosted part's threshold, the limit from that
// threshold on, the JSON list of the values taken as they are, the fallback
// for any other value, and the limit on GitHub-hosted runners.
var integrationMaxParallelRE = regexp.MustCompile(
	`^\$\{\{ ` +
		regexp.QuoteMeta(`(github.server_url != 'https://github.com' || needs.preflight.outputs.runner_docker != '"ubuntu-latest"')`) +
		` && \(vars\.CI_SELF_HOSTED_BIGDISK_DOCKER >= (\d+) && (\d+)` +
		` \|\| contains\(fromJSON\('([^']*)'\), vars\.CI_SELF_HOSTED_BIGDISK_DOCKER\)` +
		` && fromJSON\(vars\.CI_SELF_HOSTED_BIGDISK_DOCKER\)` +
		` \|\| (\d+)\) \|\| (\d+) \}\}$`)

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

// integrationMaxParallelParts returns the groups of integrationMaxParallelRE
// in the integration job's max-parallel, and the number of shards in
// IT_SHARDS.
func integrationMaxParallelParts(t *testing.T) (parts []string, shardCount int) {
	t.Helper()
	expr := integrationMaxParallel(t)
	m := integrationMaxParallelRE.FindStringSubmatch(expr)
	if m == nil {
		t.Fatalf("integration job's max-parallel does not have the form\n%s\ngot\n%s", integrationMaxParallelRE, expr)
	}
	shards, _ := integrationShards(t)
	if len(shards) == 0 {
		t.Fatal("integration-shards' IT_SHARDS names no shard")
	}
	return m[1:], len(shards)
}

// TestIntegrationParallelSelfHostedLimitStopsAtTheShardCount checks that on
// self-hosted runners a runner count equal to or over the number of shards
// gives the number of shards.
func TestIntegrationParallelSelfHostedLimitStopsAtTheShardCount(t *testing.T) {
	parts, n := integrationMaxParallelParts(t)
	want := strconv.Itoa(n)
	if parts[0] != want || parts[1] != want {
		t.Errorf("a runner count >= %s gives max-parallel %s; want >= %s to give %s, the number of shards in IT_SHARDS",
			parts[0], parts[1], want, want)
	}
}

// TestIntegrationParallelTakesOnlyWholeRunnerCounts checks that the runner
// counts taken as they are are exactly the whole numbers from 1 to one below
// the number of shards. They are JSON strings, as the variable is a string:
// against numbers, contains would also take a value such as "2.0".
func TestIntegrationParallelTakesOnlyWholeRunnerCounts(t *testing.T) {
	parts, n := integrationMaxParallelParts(t)
	var got []string
	if err := json.Unmarshal([]byte(parts[2]), &got); err != nil {
		t.Fatalf("the accepted runner counts %s are not a JSON list of strings: %v", parts[2], err)
	}
	var want []string
	for i := 1; i < n; i++ {
		want = append(want, strconv.Itoa(i))
	}
	if !slices.Equal(got, want) {
		t.Errorf("the accepted runner counts are %q; want %q for %d shards in IT_SHARDS", got, want, n)
	}
}

// TestIntegrationParallelFallsBackToFour checks that any other value of the
// variable, or none, gives four shards at once on self-hosted runners.
func TestIntegrationParallelFallsBackToFour(t *testing.T) {
	parts, _ := integrationMaxParallelParts(t)
	if parts[3] != "4" {
		t.Errorf("the self-hosted fallback of max-parallel is %s; want 4", parts[3])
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
