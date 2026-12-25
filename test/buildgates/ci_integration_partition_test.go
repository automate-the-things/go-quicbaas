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

// TestIntegrationShardsPartitionTodaysSuite proves the eighteen integration
// shards (#3002, #3054, #3482) run today's suite exactly once: every package
// in exactly one shard except the file-split packages (cli, iam, secrets),
// each shared by its own shards and split by test file (checked by
// cli_shards_test.go), and each shard drawn from one of the four former
// shards.
func TestIntegrationShardsPartitionTodaysSuite(t *testing.T) {
	pkgs := integrationPackages(t)

	names := strings.Fields(shardScript(t, "", "--list"))
	wantNames := []string{
		"cli-1", "cli-2", "cli-3", "cli-4", "cli-5", "cli-6", "cli-7",
		"iam-1", "iam-2", "core-1", "core-2", "secrets-1", "secrets-2",
		"rest1-1", "rest1-2", "rest2-1", "rest2-2", "rest2-3",
	}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("shard_packages.sh --list = %v; want %v", names, wantNames)
	}
	from := map[string]string{
		"cli-1": "cli", "cli-2": "cli", "cli-3": "cli", "cli-4": "cli", "cli-5": "cli", "cli-6": "cli", "cli-7": "cli",
		"iam-1": "iam", "iam-2": "iam", "core-1": "core", "core-2": "core",
		"secrets-1": "rest", "secrets-2": "rest",
		"rest1-1": "rest", "rest1-2": "rest", "rest2-1": "rest", "rest2-2": "rest", "rest2-3": "rest",
	}
	// splitShards maps each file-split package to the shards that share it.
	splitShards := map[string][]string{}
	for _, sp := range fileSplitPackages {
		pkg := integrationModule + "/test/integration/" + sp.dir
		for _, name := range names {
			if strings.HasPrefix(name, sp.prefix) {
				splitShards[pkg] = append(splitShards[pkg], name)
			}
		}
		if len(splitShards[pkg]) < 2 {
			t.Errorf("file-split package %s has shards %v; want at least two", sp.dir, splitShards[pkg])
		}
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
		if want, ok := splitShards[p]; ok {
			if !slices.Equal(got, want) {
				t.Errorf("%s is selected by %v; want exactly %v", p, got, want)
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
		if fileSplitPackageOf(name) != nil {
			continue
		}
		if f := strings.TrimSpace(shardScript(t, "", "--run", name)); f != "" {
			t.Errorf("--run %s = %q; want none", name, f)
		}
		if f := strings.TrimSpace(shardScript(t, "", "--files", name)); f != "" {
			t.Errorf("--files %s = %q; want none", name, f)
		}
	}
}
