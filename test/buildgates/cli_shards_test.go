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

// cliTestScope is how TestCLIShardsCoverEveryTest treats a cli test file by
// its build constraint.
type cliTestScope int

const (
	cliInScope    cliTestScope = iota // exactly `integration`: one cli shard runs it
	cliOutOfScope                     // run outside the cli shards (rag, ollama)
)

// cliOutOfScopeConstraints are the constraints whose cli tests no cli shard
// runs: each such file is named in cli_excluded in
// test/integration/shard_packages.sh (`--excluded`), which gives the reason and
// the on-demand command, and TestCLIShardsListEveryFile checks that it is.
var cliOutOfScopeConstraints = []string{"integration && rag", "integration && ollama"}

// cliFileScope reads the //go:build line of a parsed cli test file.
func cliFileScope(t *testing.T, path string, f *ast.File) cliTestScope {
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
	got := "<none>"
	if expr != nil {
		got = expr.String()
	}
	switch {
	case got == "integration":
		return cliInScope
	case slices.Contains(cliOutOfScopeConstraints, got):
		return cliOutOfScope
	}
	t.Errorf("%s: build constraint %q is neither `integration` nor one of %q; decide which cli shard runs it (test/integration/shard_packages.sh) and update this test",
		path, got, cliOutOfScopeConstraints)
	return cliOutOfScope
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

// TestCLIShardsCoverEveryTest checks that the cli integration shards
// (test/integration/shard_packages.sh --run cli-N) together run every cli
// test once: each top-level Test func of a cli test file tagged exactly
// `integration` matches exactly one cli shard's -run pattern, each shard
// matches at least one such test, and no rag or Ollama test matches any.
// A file with any other build constraint fails the test, so a new tag is a
// decision, not a silent skip.
func TestCLIShardsCoverEveryTest(t *testing.T) {
	dir := filepath.Join(repoRoot, "test", "integration", "cli")
	files, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("no test files in %s", dir)
	}
	inScope := map[string]string{}  // Test func -> file
	outScope := map[string]string{} // Test func -> file
	fset := token.NewFileSet()
	for _, path := range files {
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		into := inScope
		if cliFileScope(t, path, f) == cliOutOfScope {
			into = outScope
		}
		for _, decl := range f.Decls {
			if d, ok := decl.(*ast.FuncDecl); ok && isTopLevelTest(d) {
				into[d.Name.Name] = filepath.Base(path)
			}
		}
	}
	if len(inScope) == 0 {
		t.Fatalf("no in-scope Test func in %s", dir)
	}

	list := exec.Command("sh", "test/integration/shard_packages.sh", "--list")
	list.Dir = repoRoot
	out, err := list.Output()
	if err != nil {
		t.Fatalf("shard_packages.sh --list: %v", err)
	}
	patterns := map[string]*regexp.Regexp{}
	var cliShards []string
	for _, shard := range strings.Fields(string(out)) {
		if !strings.HasPrefix(shard, "cli-") {
			continue
		}
		cmd := exec.Command("sh", "test/integration/shard_packages.sh", "--run", shard)
		cmd.Dir = repoRoot
		run, err := cmd.Output()
		if err != nil {
			t.Fatalf("shard_packages.sh --run %s: %v", shard, err)
		}
		re, err := regexp.Compile(strings.TrimSpace(string(run)))
		if err != nil {
			t.Fatalf("shard %s: -run pattern does not compile: %v", shard, err)
		}
		patterns[shard] = re
		cliShards = append(cliShards, shard)
	}
	if len(cliShards) == 0 {
		t.Fatal("shard_packages.sh --list names no cli-N shard")
	}

	matches := func(name string) []string {
		var in []string
		for _, shard := range cliShards {
			if patterns[shard].MatchString(name) {
				in = append(in, shard)
			}
		}
		return in
	}
	var none, several []string
	perShard := map[string]int{}
	for name, file := range inScope {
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
		t.Errorf("cli tests in no cli shard (add the file to cli_files in test/integration/shard_packages.sh):\n  %s",
			strings.Join(none, "\n  "))
	}
	if len(several) > 0 {
		t.Errorf("cli tests in more than one cli shard:\n  %s", strings.Join(several, "\n  "))
	}
	for _, shard := range cliShards {
		if perShard[shard] == 0 {
			t.Errorf("cli shard %s matches no in-scope cli test", shard)
		}
	}
	var leaked []string
	for name, file := range outScope {
		if in := matches(name); len(in) > 0 {
			leaked = append(leaked, name+" ("+file+") in "+strings.Join(in, ", "))
		}
	}
	sort.Strings(leaked)
	if len(leaked) > 0 {
		t.Errorf("rag or Ollama cli tests matched by a cli shard:\n  %s", strings.Join(leaked, "\n  "))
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

// TestCLIShardsListEveryFile checks the cli test FILES, not only their Test
// funcs: a file with exactly the integration build tag is in exactly one cli
// shard's cli_files list (so a file of helpers only is not forgotten), and
// every other cli test file is named in cli_excluded, never in a list.
func TestCLIShardsListEveryFile(t *testing.T) {
	dir := filepath.Join(repoRoot, "test", "integration", "cli")
	paths, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatalf("no test files in %s", dir)
	}
	scope := map[string]cliTestScope{}
	fset := token.NewFileSet()
	for _, path := range paths {
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		scope[filepath.Base(path)] = cliFileScope(t, path, f)
	}

	listedIn := map[string][]string{} // file -> cli shards listing it
	var cliShards int
	for _, shard := range shardScriptLines(t, "--list") {
		if !strings.HasPrefix(shard, "cli-") {
			continue
		}
		cliShards++
		for _, name := range shardScriptLines(t, "--files", shard) {
			listedIn[name] = append(listedIn[name], shard)
		}
	}
	if cliShards == 0 {
		t.Fatal("shard_packages.sh --list names no cli-N shard")
	}
	excluded := map[string]bool{}
	for _, name := range shardScriptLines(t, "--excluded") {
		excluded[name] = true
	}

	var none, several, notExcluded, inExcluded, missing []string
	for name, s := range scope {
		in := listedIn[name]
		if s == cliInScope {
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
			several = append(several, name+" (rag or Ollama) in "+strings.Join(in, ", "))
		}
	}
	for name, in := range listedIn {
		if _, ok := scope[name]; !ok {
			missing = append(missing, name+" (listed in "+strings.Join(in, ", ")+")")
		}
	}
	for name := range excluded {
		if _, ok := scope[name]; !ok {
			missing = append(missing, name+" (in cli_excluded)")
		}
	}
	report := func(list []string, format string) {
		if len(list) == 0 {
			return
		}
		sort.Strings(list)
		t.Errorf(format, strings.Join(list, "\n  "))
	}
	report(none, "cli test files in no cli shard list (add it to cli_files in test/integration/shard_packages.sh):\n  %s")
	report(several, "cli test files in more than one cli shard list, or rag or Ollama files in a list:\n  %s")
	report(notExcluded, "rag or Ollama cli test files not named in cli_excluded in test/integration/shard_packages.sh:\n  %s")
	report(inExcluded, "cli test files with exactly the integration tag named in cli_excluded (add it to one cli_files list instead):\n  %s")
	report(missing, "names in test/integration/shard_packages.sh that are not a test file in test/integration/cli:\n  %s")
}
