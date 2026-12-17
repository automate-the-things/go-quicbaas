package kubernetes

import (
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// gatePath is this package's import path.
const gatePath = "github.com/jeremyhahn/go-quicbaas/pkg/kubernetes"

// tagAllowed lists the repository-relative directories whose files may carry
// the kubernetes build tag: the CRI endpoint and the Kubernetes adapters live
// here, so the unit model, key release, policy and image encryption, which
// live elsewhere, can never be behind it.
var tagAllowed = []string{"pkg/kubernetes/"}

// importAllowed lists the directories whose files may import this package:
// the package itself, the binaries that select a component, and the
// kubernetes-build-tag integration suite. A library package outside them
// importing the gate would put its own behaviour behind the tag.
var importAllowed = []string{"pkg/kubernetes/", "cmd/", "test/integration/kubernetes_build_tag/"}

func under(rel string, dirs []string) bool {
	for _, d := range dirs {
		if strings.HasPrefix(rel, d) {
			return true
		}
	}
	return false
}

// mentionsTag reports whether expr names tag anywhere, negated or not.
func mentionsTag(expr constraint.Expr, tag string) bool {
	switch e := expr.(type) {
	case *constraint.TagExpr:
		return e.Tag == tag
	case *constraint.NotExpr:
		return mentionsTag(e.X, tag)
	case *constraint.AndExpr:
		return mentionsTag(e.X, tag) || mentionsTag(e.Y, tag)
	case *constraint.OrExpr:
		return mentionsTag(e.X, tag) || mentionsTag(e.Y, tag)
	}
	return false
}

// scopeViolations returns what is wrong with the Go file rel (a
// repository-relative, slash-separated path) whose source is src: a build
// constraint naming the kubernetes tag outside tagAllowed, or an import of
// this package outside importAllowed. An unparsable file is a violation, so
// the check never passes on a file it could not read.
func scopeViolations(rel string, src []byte) []string {
	var out []string
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, rel, src, parser.ImportsOnly|parser.ParseComments)
	if err != nil {
		return []string{rel + ": cannot parse: " + err.Error()}
	}
	for _, cg := range f.Comments {
		if cg.Pos() >= f.Package {
			break
		}
		for _, c := range cg.List {
			if !constraint.IsGoBuild(c.Text) {
				continue
			}
			expr, perr := constraint.Parse(c.Text)
			if perr != nil {
				out = append(out, rel+": bad build constraint: "+perr.Error())
				continue
			}
			if mentionsTag(expr, BuildTag) && !under(rel, tagAllowed) {
				out = append(out, rel+": carries the kubernetes build tag outside "+strings.Join(tagAllowed, ", "))
			}
		}
	}
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		if p == gatePath && !under(rel, importAllowed) {
			out = append(out, rel+": imports "+gatePath+" outside "+strings.Join(importAllowed, ", "))
		}
	}
	return out
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil &&
			strings.HasPrefix(string(b), "module github.com/jeremyhahn/go-quicbaas\n") {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go-quicbaas repository root not found above the test directory")
		}
		dir = parent
	}
}

// TestKubernetesTagScope walks every Go file of the repository and fails on a
// kubernetes build constraint or a gate import outside its allowed
// directories.
func TestKubernetesTagScope(t *testing.T) {
	root := repoRoot(t)
	files := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		src, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		files++
		for _, v := range scopeViolations(filepath.ToSlash(rel), src) {
			t.Error(v)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	if files < 100 {
		t.Fatalf("walked only %d Go files under %s; the scan did not reach the tree", files, root)
	}
}

func TestScopeViolations(t *testing.T) {
	cases := []struct {
		name string
		rel  string
		src  string
		want int
	}{
		{"tag inside the gate package", "pkg/kubernetes/cri/server.go", "//go:build kubernetes\n\npackage cri\n", 0},
		{"tag on policy", "pkg/policy/engine.go", "//go:build kubernetes\n\npackage policy\n", 1},
		{"negated tag on the unit runtime", "internal/containerruntime/x.go", "//go:build linux && !kubernetes\n\npackage containerruntime\n", 1},
		{"tag in an or on image encryption", "pkg/ociregistry/enc.go", "//go:build rag || kubernetes\n\npackage ociregistry\n", 1},
		{"other tag on policy", "pkg/policy/x.go", "//go:build rag\n\npackage policy\n", 0},
		{"tag word in a comment after package", "pkg/policy/y.go", "package policy\n\n//go:build kubernetes\n", 0},
		{"gate import from key release", "pkg/xkms/release.go", "package xkms\n\nimport _ \"" + gatePath + "\"\n", 1},
		{"gate import from a binary", "cmd/quicbaasd/main.go", "package main\n\nimport _ \"" + gatePath + "\"\n", 0},
		{"unparsable file", "pkg/policy/z.go", "not go", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := scopeViolations(tc.rel, []byte(tc.src))
			if len(got) != tc.want {
				t.Fatalf("scopeViolations(%s) = %q, want %d violation(s)", tc.rel, got, tc.want)
			}
		})
	}
}
