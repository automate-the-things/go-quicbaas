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
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os/exec"
	"path/filepath"
	"regexp"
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

// TestIntegrationShardsPartitionTodaysSuite proves the seven integration
// shards (#3002) run today's suite exactly once: every package in exactly one
// shard except the cli package, which cli1 and cli2 share and split by
// top-level test name, each shard drawn from one of the four former shards,
// and the cli split's -run and -skip patterns complements over every cli test.
func TestIntegrationShardsPartitionTodaysSuite(t *testing.T) {
	pkgs := integrationPackages(t)
	cliPkg := integrationModule + "/test/integration/cli"

	names := strings.Fields(shardScript(t, "", "--list"))
	wantNames := []string{"cli1", "cli2", "iam", "core", "secrets", "rest1", "rest2"}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("shard_packages.sh --list = %v; want %v", names, wantNames)
	}
	from := map[string]string{
		"cli1": "cli", "cli2": "cli", "iam": "iam", "core": "core",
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
			if !slices.Equal(got, []string{"cli1", "cli2"}) {
				t.Errorf("%s is selected by %v; want exactly [cli1 cli2]", p, got)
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

	// The cli split: cli1 runs -run=RE, cli2 -skip=RE with the same RE.
	cli1 := strings.TrimSpace(shardScript(t, "", "--flags", "cli1"))
	cli2 := strings.TrimSpace(shardScript(t, "", "--flags", "cli2"))
	re, ok := strings.CutPrefix(cli1, "-run=")
	if !ok || re == "" {
		t.Fatalf("--flags cli1 = %q; want -run=RE", cli1)
	}
	if skip, ok := strings.CutPrefix(cli2, "-skip="); !ok || skip != re {
		t.Fatalf("--flags cli2 = %q; want -skip=%s (cli1's pattern)", cli2, re)
	}
	if strings.Contains(re, "/") {
		t.Fatalf("cli split pattern %q holds a /; it must filter top-level tests only", re)
	}
	rx, err := regexp.Compile(re)
	if err != nil {
		t.Fatalf("cli split pattern %q: %v", re, err)
	}
	files, err := filepath.Glob(filepath.Join(repoRoot, "test", "integration", "cli", "*_test.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("glob test/integration/cli/*_test.go: %d files, %v", len(files), err)
	}
	topLevel := regexp.MustCompile(`^Test[^a-z]`)
	var inCli1, inCli2 int
	fset := token.NewFileSet()
	for _, f := range files {
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		for _, d := range af.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Type.Params == nil || len(fn.Type.Params.List) != 1 ||
				len(fn.Type.Params.List[0].Names) > 1 {
				continue
			}
			name := fn.Name.Name
			if name != "TestMain" && (name == "Test" || topLevel.MatchString(name)) {
				// go test -run=RE runs name when RE matches; -skip=RE runs it when RE does not.
				runs1 := rx.MatchString(name)
				runs2 := !rx.MatchString(name)
				if runs1 == runs2 {
					t.Errorf("cli test %s runs in cli1=%v and cli2=%v; want exactly one", name, runs1, runs2)
				}
				if runs1 {
					inCli1++
				} else {
					inCli2++
				}
			}
		}
	}
	if inCli1 < 40 || inCli2 < 400 {
		t.Errorf("cli split: %d tests in cli1, %d in cli2; want at least 40 and 400", inCli1, inCli2)
	}

	for _, name := range names {
		if name == "cli1" || name == "cli2" {
			continue
		}
		if f := strings.TrimSpace(shardScript(t, "", "--flags", name)); f != "" {
			t.Errorf("--flags %s = %q; want none", name, f)
		}
	}
}
