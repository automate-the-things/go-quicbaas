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
	"io/fs"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

const integrationModule = "github.com/jeremyhahn/go-quicbaas"

// oldIntegrationShard is the four-shard rule of test/integration/shard_packages.sh
// at BASE 6d06be82c (before #3002): cli, iam, core (cluster, api/grpc, auth,
// scheduler), and rest for every other package.
func oldIntegrationShard(pkg string) string {
	switch {
	case strings.HasSuffix(pkg, "/test/integration/cli"):
		return "cli"
	case strings.HasSuffix(pkg, "/test/integration/iam"):
		return "iam"
	case strings.HasSuffix(pkg, "/test/integration/cluster"),
		strings.HasSuffix(pkg, "/test/integration/api/grpc"),
		strings.HasSuffix(pkg, "/test/integration/auth"),
		strings.HasSuffix(pkg, "/test/integration/scheduler"):
		return "core"
	default:
		return "rest"
	}
}

// integrationPackages lists every directory under test/integration holding a
// .go file, as an import path, plus cmd/quicbaasd (the compose command's
// CMD_E2E_PKGS).
func integrationPackages(t *testing.T) []string {
	t.Helper()
	seen := map[string]bool{}
	root := filepath.Join(repoRoot, "test", "integration")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".go" {
			return nil
		}
		rel, err := filepath.Rel(repoRoot, filepath.Dir(path))
		if err != nil {
			return err
		}
		seen[integrationModule+"/"+filepath.ToSlash(rel)] = true
		return nil
	})
	if err != nil {
		t.Fatalf("walk test/integration: %v", err)
	}
	pkgs := []string{integrationModule + "/cmd/quicbaasd"}
	for p := range seen {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)
	if len(pkgs) < 40 {
		t.Fatalf("found %d integration packages; want at least 40", len(pkgs))
	}
	return pkgs
}

// shardScript runs test/integration/shard_packages.sh with args and stdin.
func shardScript(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command("sh", append([]string{"test/integration/shard_packages.sh"}, args...)...)
	cmd.Dir = repoRoot
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("shard_packages.sh %v: %v", args, err)
	}
	return string(out)
}

// TestIntegrationShardsPartitionTodaysSuite proves the eleven integration
// shards (#3002, #3054) run today's suite exactly once: every package in
// exactly one shard except the cli package, which cli-1 to cli-6 share and
// split by test file (checked by cli_shards_test.go), and each shard drawn
// from one of the four former shards.
func TestIntegrationShardsPartitionTodaysSuite(t *testing.T) {
	pkgs := integrationPackages(t)
	cliPkg := integrationModule + "/test/integration/cli"

	names := strings.Fields(shardScript(t, "", "--list"))
	wantNames := []string{"cli-1", "cli-2", "cli-3", "cli-4", "cli-5", "cli-6", "iam", "core", "secrets", "rest1", "rest2"}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("shard_packages.sh --list = %v; want %v", names, wantNames)
	}
	from := map[string]string{
		"cli-1": "cli", "cli-2": "cli", "cli-3": "cli", "cli-4": "cli", "cli-5": "cli", "cli-6": "cli",
		"iam": "iam", "core": "core",
		"secrets": "rest", "rest1": "rest", "rest2": "rest",
	}

	input := strings.Join(pkgs, "\n") + "\n"
	selectedBy := map[string][]string{}
	for _, name := range names {
		sel := strings.Fields(shardScript(t, input, name))
		if len(sel) == 0 {
			t.Errorf("shard %s selects no package", name)
		}
		for _, p := range sel {
			selectedBy[p] = append(selectedBy[p], name)
			if old := oldIntegrationShard(p); old != from[name] {
				t.Errorf("shard %s selects %s, which ran in the old %s shard; want only old %s packages", name, p, old, from[name])
			}
		}
	}
	for _, p := range pkgs {
		got := selectedBy[p]
		if p == cliPkg {
			if !slices.Equal(got, []string{"cli-1", "cli-2", "cli-3", "cli-4", "cli-5", "cli-6"}) {
				t.Errorf("%s is selected by %v; want exactly [cli-1 cli-2 cli-3 cli-4 cli-5 cli-6]", p, got)
			}
			continue
		}
		if len(got) != 1 {
			t.Errorf("%s is selected by %v; want exactly one shard", p, got)
		}
	}
	for p := range selectedBy {
		if !slices.Contains(pkgs, p) {
			t.Errorf("a shard selects %s, which is not in the input", p)
		}
	}

	for _, name := range names {
		if strings.HasPrefix(name, "cli-") {
			continue
		}
		if f := strings.TrimSpace(shardScript(t, "", "--run", name)); f != "" {
			t.Errorf("--run %s = %q; want none", name, f)
		}
	}
}
