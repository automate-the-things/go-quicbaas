package pluginhost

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

// hostPrefix is the import path every package of the host's own code is under.
const hostPrefix = "github.com/jeremyhahn/go-quicbaas/pkg/pluginhost/"

// untagged are the files, relative to this directory, a build without the tag
// compiles. Host code never goes in them.
var untagged = map[string]bool{"gate.go": true, "host_off.go": true}

// requiresTag reports whether src compiles only with BuildTag: its constraint
// is false for every build that lacks the tag, whatever its other tags are.
func requiresTag(expr constraint.Expr) bool {
	switch e := expr.(type) {
	case *constraint.TagExpr:
		return e.Tag == BuildTag
	case *constraint.AndExpr:
		return requiresTag(e.X) || requiresTag(e.Y)
	case *constraint.OrExpr:
		return requiresTag(e.X) && requiresTag(e.Y)
	}
	return false
}

// violations returns what is wrong with the non-test file rel of this package's
// tree: host code a build without the tag would compile, or an import of host
// code from a file such a build compiles. An unparsable file is a violation.
func violations(rel string, src []byte) []string {
	f, err := parser.ParseFile(token.NewFileSet(), rel, src, parser.ImportsOnly|parser.ParseComments)
	if err != nil {
		return []string{rel + ": cannot parse: " + err.Error()}
	}
	tagged := false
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
				return []string{rel + ": bad build constraint: " + perr.Error()}
			}
			tagged = requiresTag(expr)
		}
	}
	if tagged {
		return nil
	}
	var out []string
	if !untagged[rel] {
		out = append(out, rel+": compiles without the build tag "+BuildTag)
	}
	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); strings.HasPrefix(p, hostPrefix) {
			out = append(out, rel+": imports "+p+" in a build without the tag")
		}
	}
	return out
}

// TestHostCodeCarriesTheTag walks this package's tree: every file but the gate
// compiles only under the build tag.
func TestHostCodeCarriesTheTag(t *testing.T) {
	seen := map[string]bool{}
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(path)
		seen[rel] = true
		for _, v := range violations(rel, src) {
			t.Error(v)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	for _, want := range []string{"gate.go", "host_off.go", "host_on.go", "internal/host/host.go"} {
		if !seen[want] {
			t.Errorf("the walk did not reach %s", want)
		}
	}
}

func TestViolations(t *testing.T) {
	const tag = "//go:build quicbaas_plugin_host\n\n"
	hostImport := "import _ \"" + hostPrefix + "internal/host\"\n"
	cases := []struct {
		name, rel, src string
		want           int
	}{
		{"tagged host code", "internal/channel/a.go", tag + "package channel\n", 0},
		{"tag and platform", "internal/channel/a.go", "//go:build linux && quicbaas_plugin_host\n\npackage channel\n", 0},
		{"untagged host code", "internal/channel/a.go", "package channel\n", 1},
		{"tag or platform", "internal/channel/a.go", "//go:build linux || quicbaas_plugin_host\n\npackage channel\n", 1},
		{"negated tag", "internal/channel/a.go", "//go:build !quicbaas_plugin_host\n\npackage channel\n", 1},
		{"tag after the package clause", "internal/channel/a.go", "package channel\n\n" + tag, 1},
		{"gate", "gate.go", "package pluginhost\n", 0},
		{"gate importing host code", "gate.go", "package pluginhost\n\n" + hostImport, 1},
		{"tagged file importing host code", "host_on.go", tag + "package pluginhost\n\n" + hostImport, 0},
		{"unparsable", "gate.go", "not go", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := violations(tc.rel, []byte(tc.src)); len(got) != tc.want {
				t.Fatalf("violations = %q, want %d", got, tc.want)
			}
		})
	}
}
