package buildgates

import (
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// testScope is how the file-split shard checks treat a test file of a
// file-split package by its build constraint.
type testScope int

const (
	inScope    testScope = iota // one of the package's shards runs it
	outOfScope                  // run outside the package's shards (cli: rag, ollama; cluster: deployment and scheduler proofs)
)

// cliOutOfScopeConstraints are the constraints whose cli tests no cli shard
// runs: each such file is named in cli_excluded in
// test/integration/shard_packages.sh (`--excluded`), which gives the reason and
// the on-demand command, and TestCLIShardsListEveryFile checks that it is.
var cliOutOfScopeConstraints = []string{"integration && rag", "integration && ollama"}

// clusterInScopeConstraints are the constraints whose cluster tests a core
// shard runs. The files that also need grpc and quic are listed in a shard so
// that they run if the suite's tag set ever includes grpc.
var clusterInScopeConstraints = []string{
	"integration",
	"integration && rest",
	"integration && rest && grpc && quic",
}

// clusterOutOfScopeConstraints are the constraints whose cluster tests no core
// shard runs: each such file is named in cluster_excluded in
// test/integration/shard_packages.sh (`--excluded cluster`) and has a make
// target of its own against its own stack.
var clusterOutOfScopeConstraints = []string{"integration && deployment_proof", "integration && scheduler_proof"}

// noConstraint stands for a test file without a //go:build line.
const noConstraint = "<none>"

// fileSplitPackage is a package under test/integration that several shards
// share, each running only the Test funcs of its own test files
// (test/integration/shard_packages.sh --files and --run).
type fileSplitPackage struct {
	dir        string   // directory under test/integration
	prefix     string   // shard name prefix: the shards are prefix1, prefix2, ...
	inScope    []string // build constraints whose files one of its shards runs
	outOfScope []string // build constraints whose files no shard runs (named in --excluded dir)
}

// fileSplitPackages are the packages shard_packages.sh splits by test file.
// cli and cluster have an exclusion list (cli_excluded, cluster_excluded);
// every iam test file is in one of its shards. An iam file without a build constraint
// compiles into the integration build too, so one iam shard runs it.
var fileSplitPackages = []fileSplitPackage{
	{dir: "cli", prefix: "cli-", inScope: []string{"integration"}, outOfScope: cliOutOfScopeConstraints},
	{dir: "iam", prefix: "iam-", inScope: []string{"integration", noConstraint}},
	{dir: "cluster", prefix: "core-", inScope: clusterInScopeConstraints, outOfScope: clusterOutOfScopeConstraints},
}

// fileSplitPackageOf returns the file-split package shard name splits, or nil
// for a package shard.
func fileSplitPackageOf(name string) *fileSplitPackage {
	for i := range fileSplitPackages {
		if strings.HasPrefix(name, fileSplitPackages[i].prefix) {
			return &fileSplitPackages[i]
		}
	}
	return nil
}

// fileScope reads the //go:build line of a parsed test file of package sp.
func fileScope(t *testing.T, sp fileSplitPackage, path string, f *ast.File) testScope {
	t.Helper()
	var expr constraint.Expr
	for _, cg := range f.Comments {
		if cg.Pos() >= f.Package {
			break
		}
		for _, c := range cg.List {
			if !constraint.IsGoBuild(c.Text) {
				continue
			}
			e, err := constraint.Parse(c.Text)
			if err != nil {
				t.Fatalf("%s: build constraint %q: %v", path, c.Text, err)
			}
			expr = e
		}
	}
	got := noConstraint
	if expr != nil {
		got = expr.String()
	}
	switch {
	case slices.Contains(sp.inScope, got):
		return inScope
	case slices.Contains(sp.outOfScope, got):
		return outOfScope
	}
	t.Errorf("%s: build constraint %q is neither one of %q nor one of %q; decide which %s shard runs it (test/integration/shard_packages.sh) and update this test",
		path, got, sp.inScope, sp.outOfScope, sp.dir)
	return outOfScope
}

// splitShards returns the shards of --list that split package sp.
func splitShards(t *testing.T, sp fileSplitPackage) []string {
	t.Helper()
	var shards []string
	for _, shard := range shardScriptLines(t, "--list") {
		if strings.HasPrefix(shard, sp.prefix) {
			shards = append(shards, shard)
		}
	}
	if len(shards) == 0 {
		t.Fatalf("shard_packages.sh --list names no %sN shard", sp.prefix)
	}
	return shards
}

// isTopLevelTest reports whether d is a top-level func TestX(*testing.T).
func isTopLevelTest(d *ast.FuncDecl) bool {
	if d.Recv != nil || !strings.HasPrefix(d.Name.Name, "Test") || d.Name.Name == "TestMain" {
		return false
	}
	params := d.Type.Params.List
	if len(params) != 1 || len(params[0].Names) > 1 {
		return false
	}
	star, ok := params[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "testing" && sel.Sel.Name == "T"
}

// TestCLIShardsCoverEveryTest checks, for each file-split package (cli, iam,
// cluster), that its shards (test/integration/shard_packages.sh --run
// <prefix>N) together run every one of its tests once: each top-level Test
// func of an in-scope test file matches exactly one of the package's -run
// patterns, each shard matches at least one such test, and no out-of-scope
// test (cli: rag or Ollama; cluster: the proofs) matches any. A file with any other build
// constraint fails the test, so a new tag is a decision, not a silent skip.
func TestCLIShardsCoverEveryTest(t *testing.T) {
	for _, sp := range fileSplitPackages {
		t.Run(sp.dir, func(t *testing.T) { checkShardsCoverEveryTest(t, sp) })
	}
}

func checkShardsCoverEveryTest(t *testing.T, sp fileSplitPackage) {
	dir := filepath.Join(repoRoot, "test", "integration", sp.dir)
	files, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("no test files in %s", dir)
	}
	inTests := map[string]string{}  // Test func -> file
	outTests := map[string]string{} // Test func -> file
	fset := token.NewFileSet()
	for _, path := range files {
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		into := inTests
		if fileScope(t, sp, path, f) == outOfScope {
			into = outTests
		}
		for _, decl := range f.Decls {
			if d, ok := decl.(*ast.FuncDecl); ok && isTopLevelTest(d) {
				into[d.Name.Name] = filepath.Base(path)
			}
		}
	}
	if len(inTests) == 0 {
		t.Fatalf("no in-scope Test func in %s", dir)
	}

	shards := splitShards(t, sp)
	patterns := map[string]*regexp.Regexp{}
	for _, shard := range shards {
		run := strings.Join(shardScriptLines(t, "--run", shard), " ")
		re, err := regexp.Compile(run)
		if err != nil {
			t.Fatalf("shard %s: -run pattern does not compile: %v", shard, err)
		}
		patterns[shard] = re
	}

	matches := func(name string) []string {
		var in []string
		for _, shard := range shards {
			if patterns[shard].MatchString(name) {
				in = append(in, shard)
			}
		}
		return in
	}
	var none, several []string
	perShard := map[string]int{}
	for name, file := range inTests {
		in := matches(name)
		switch len(in) {
		case 0:
			none = append(none, name+" ("+file+")")
		case 1:
			perShard[in[0]]++
		default:
			several = append(several, name+" ("+file+") in "+strings.Join(in, ", "))
		}
	}
	sort.Strings(none)
	sort.Strings(several)
	if len(none) > 0 {
		t.Errorf("%s tests in no %s shard (add the file to %s_files in test/integration/shard_packages.sh):\n  %s",
			sp.dir, sp.dir, sp.dir, strings.Join(none, "\n  "))
	}
	if len(several) > 0 {
		t.Errorf("%s tests in more than one %s shard:\n  %s", sp.dir, sp.dir, strings.Join(several, "\n  "))
	}
	for _, shard := range shards {
		if perShard[shard] == 0 {
			t.Errorf("%s shard %s matches no in-scope %s test", sp.dir, shard, sp.dir)
		}
	}
	var leaked []string
	for name, file := range outTests {
		if in := matches(name); len(in) > 0 {
			leaked = append(leaked, name+" ("+file+") in "+strings.Join(in, ", "))
		}
	}
	sort.Strings(leaked)
	if len(leaked) > 0 {
		t.Errorf("out-of-scope %s tests matched by a %s shard:\n  %s", sp.dir, sp.dir, strings.Join(leaked, "\n  "))
	}
}

// shardScriptLines runs test/integration/shard_packages.sh with args and
// returns the words it prints.
func shardScriptLines(t *testing.T, args ...string) []string {
	t.Helper()
	cmd := exec.Command("sh", append([]string{"test/integration/shard_packages.sh"}, args...)...)
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("shard_packages.sh %s: %v", strings.Join(args, " "), err)
	}
	return strings.Fields(string(out))
}

// TestCLIShardsListEveryFile checks, for each file-split package, its test
// FILES, not only their Test funcs: an in-scope file is in exactly one of
// its shards' file lists (so a file of helpers only is not forgotten), and
// every other test file is named in the package's exclusion list
// (`--excluded <dir>`: cli_excluded, cluster_excluded), never in a shard's
// list. iam has no out-of-scope file and no exclusion list.
func TestCLIShardsListEveryFile(t *testing.T) {
	for _, sp := range fileSplitPackages {
		t.Run(sp.dir, func(t *testing.T) { checkShardsListEveryFile(t, sp) })
	}
}

func checkShardsListEveryFile(t *testing.T, sp fileSplitPackage) {
	dir := filepath.Join(repoRoot, "test", "integration", sp.dir)
	paths, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatalf("no test files in %s", dir)
	}
	scope := map[string]testScope{}
	fset := token.NewFileSet()
	for _, path := range paths {
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		scope[filepath.Base(path)] = fileScope(t, sp, path, f)
	}

	listedIn := map[string][]string{} // file -> shards listing it
	for _, shard := range splitShards(t, sp) {
		for _, name := range shardScriptLines(t, "--files", shard) {
			listedIn[name] = append(listedIn[name], shard)
		}
	}
	excluded := map[string]bool{}
	if len(sp.outOfScope) > 0 {
		for _, name := range shardScriptLines(t, "--excluded", sp.dir) {
			excluded[name] = true
		}
	}

	var none, several, notExcluded, inExcluded, missing []string
	for name, s := range scope {
		in := listedIn[name]
		if s == inScope {
			switch {
			case len(in) == 0:
				none = append(none, name)
			case len(in) > 1:
				several = append(several, name+" in "+strings.Join(in, ", "))
			}
			if excluded[name] {
				inExcluded = append(inExcluded, name)
			}
			continue
		}
		if !excluded[name] {
			notExcluded = append(notExcluded, name)
		}
		if len(in) > 0 {
			several = append(several, name+" (out of scope) in "+strings.Join(in, ", "))
		}
	}
	for name, in := range listedIn {
		if _, ok := scope[name]; !ok {
			missing = append(missing, name+" (listed in "+strings.Join(in, ", ")+")")
		}
	}
	for name := range excluded {
		if _, ok := scope[name]; !ok {
			missing = append(missing, name+" (in "+sp.dir+"_excluded)")
		}
	}
	report := func(list []string, format string) {
		if len(list) == 0 {
			return
		}
		sort.Strings(list)
		t.Errorf(format, sp.dir, strings.Join(list, "\n  "))
	}
	report(none, "%s test files in no shard list (add it to its _files list in test/integration/shard_packages.sh):\n  %s")
	report(several, "%s test files in more than one shard list, or out-of-scope files in a list:\n  %s")
	report(notExcluded, "out-of-scope %s test files not named in an exclusion list in test/integration/shard_packages.sh:\n  %s")
	report(inExcluded, "in-scope %s test files named in its _excluded list (add it to one shard list instead):\n  %s")
	report(missing, "names in test/integration/shard_packages.sh that are not a %s test file:\n  %s")
}
