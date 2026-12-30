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
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// goXKMSSDK is the go-xkms SDK package, the one source of the peer
	// attestation verifier.
	goXKMSSDK = "github.com/jeremyhahn/go-xkms/sdk/go"

	// peerVerifierHome is the one file that declares the verifier's names.
	peerVerifierHome = "sdk/go/xkms/xkms.go"
)

// peerVerifierNames are the package-level names of the peer attestation
// verifier that peerVerifierHome re-exports from goXKMSSDK.
var peerVerifierNames = []string{
	"NewPeerAttestationVerifier",
	"PeerAttestationVerifier",
	"PeerVerifierOption",
	"WithPeerVerifierClock",
}

// TestNoLocalPeerVerifier checks that the repository keeps no peer
// attestation verifier of its own: the verifier's names are declared in
// peerVerifierHome only, each as an alias or value of the go-xkms SDK package.
func TestNoLocalPeerVerifier(t *testing.T) {
	problems, err := peerVerifierProblemsUnder(repoRoot)
	require.NoError(t, err)
	for _, problem := range problems {
		t.Error(problem)
	}
}

func TestPeerVerifierProblemsOf(t *testing.T) {
	const (
		header  = "package xkms\nimport (\n\t\"time\"\n\txkmssdk \"" + goXKMSSDK + "\"\n)\n"
		typeOK  = "type PeerAttestationVerifier = xkmssdk.PeerAttestationVerifier\n"
		optOK   = "type PeerVerifierOption = xkmssdk.PeerVerifierOption\n"
		newOK   = "var NewPeerAttestationVerifier = xkmssdk.NewPeerAttestationVerifier\n"
		clockOK = "var WithPeerVerifierClock = xkmssdk.WithPeerVerifierClock\n"
	)
	notUpstream := func(file, name string) string {
		return file + " declares " + name + " as something other than " + goXKMSSDK + "." + name
	}
	outside := func(file, name string) string {
		return file + " declares " + name + ": only " + peerVerifierHome + " declares it"
	}
	tests := []struct {
		name string
		file string
		src  string
		want []string
	}{
		{"re-exports", peerVerifierHome, header + typeOK + optOK + newOK + clockOK, nil},
		{"grouped re-exports", peerVerifierHome, header +
			"type (\n" +
			"\tPeerAttestationVerifier = xkmssdk.PeerAttestationVerifier\n" +
			"\tPeerVerifierOption = xkmssdk.PeerVerifierOption\n)\n" +
			"var NewPeerAttestationVerifier, WithPeerVerifierClock = " +
			"xkmssdk.NewPeerAttestationVerifier, xkmssdk.WithPeerVerifierClock\n", nil},
		{"unnamed import", peerVerifierHome, "package p\nimport \"" + goXKMSSDK + "\"\n" +
			strings.ReplaceAll(typeOK+optOK+newOK+clockOK, "xkmssdk.", "xkms."), nil},
		{"local interface", peerVerifierHome, header +
			"type PeerAttestationVerifier interface{ Verify() error }\n" + optOK + newOK + clockOK,
			[]string{notUpstream(peerVerifierHome, "PeerAttestationVerifier")}},
		{"defined type over the upstream type", peerVerifierHome, header +
			typeOK + "type PeerVerifierOption xkmssdk.PeerVerifierOption\n" + newOK + clockOK,
			[]string{notUpstream(peerVerifierHome, "PeerVerifierOption")}},
		{"wrapper function", peerVerifierHome, header + typeOK + optOK +
			"func NewPeerAttestationVerifier(o ...PeerVerifierOption) PeerAttestationVerifier {\n" +
			"\treturn xkmssdk.NewPeerAttestationVerifier(o...)\n}\n" + clockOK,
			[]string{notUpstream(peerVerifierHome, "NewPeerAttestationVerifier")}},
		{"wrapper value", peerVerifierHome, header + typeOK + optOK + newOK +
			"var WithPeerVerifierClock = func(now func() time.Time) PeerVerifierOption {\n" +
			"\treturn xkmssdk.WithPeerVerifierClock(now)\n}\n",
			[]string{notUpstream(peerVerifierHome, "WithPeerVerifierClock")}},
		{"another upstream name", peerVerifierHome, header + typeOK +
			"type PeerVerifierOption = xkmssdk.PeerPolicy\n" + newOK + clockOK,
			[]string{notUpstream(peerVerifierHome, "PeerVerifierOption")}},
		{"another package", peerVerifierHome, "package xkms\nimport xkmssdk \"example.com/peer\"\n" +
			typeOK, []string{
			notUpstream(peerVerifierHome, "PeerAttestationVerifier"),
			peerVerifierHome + " no longer declares NewPeerAttestationVerifier",
			peerVerifierHome + " no longer declares PeerVerifierOption",
			peerVerifierHome + " no longer declares WithPeerVerifierClock",
		}},
		{"variable without a value", peerVerifierHome, header + typeOK + optOK + newOK +
			"var WithPeerVerifierClock func(func() time.Time) PeerVerifierOption\n",
			[]string{notUpstream(peerVerifierHome, "WithPeerVerifierClock")}},
		{"local type elsewhere", "pkg/a/a.go", "package a\ntype PeerAttestationVerifier struct{}\n",
			[]string{outside("pkg/a/a.go", "PeerAttestationVerifier")}},
		{"local function elsewhere", "pkg/a/a.go", "package a\nfunc NewPeerAttestationVerifier() {}\n",
			[]string{outside("pkg/a/a.go", "NewPeerAttestationVerifier")}},
		{"second re-export elsewhere", "pkg/a/a.go", header + clockOK,
			[]string{outside("pkg/a/a.go", "WithPeerVerifierClock")}},
		{"use, method, field and local variable", "pkg/a/a.go", header +
			"type s struct{ PeerVerifierOption int }\n" +
			"func (s) NewPeerAttestationVerifier() {\n" +
			"\tWithPeerVerifierClock := xkmssdk.WithPeerVerifierClock\n\t_ = WithPeerVerifierClock\n}\n", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := peerVerifierProblemsOf(tt.file, []byte(tt.src))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
	_, err := peerVerifierProblemsOf("src.go", []byte("not go"))
	require.Error(t, err)
}

func TestPeerVerifierProblemsUnder(t *testing.T) {
	root := t.TempDir()
	write := func(rel, src string) {
		file := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, []byte(src), 0o600))
	}
	for _, rel := range []string{
		"pkg/a/a.go",
		"pkg/a/a_test.go",
		".hidden/h.go",
		"_skip/u.go",
		"vendor/v/v.go",
		"node_modules/n/n.go",
		"pkg/a/testdata/t.go",
	} {
		write(rel, "package p\ntype PeerVerifierOption func()\n")
	}
	write("pkg/a/clean.go", "package p\n")

	_, err := peerVerifierProblemsUnder(root)
	require.ErrorIs(t, err, fs.ErrNotExist, "the walk must see "+peerVerifierHome)

	home := "package xkms\nimport xkmssdk \"" + goXKMSSDK + "\"\n"
	for _, name := range peerVerifierNames {
		keyword := "var "
		if strings.HasPrefix(name, "Peer") {
			keyword = "type "
		}
		home += keyword + name + " = xkmssdk." + name + "\n"
	}
	write(peerVerifierHome, home)
	got, err := peerVerifierProblemsUnder(root)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"pkg/a/a.go declares PeerVerifierOption: only " + peerVerifierHome + " declares it",
		"pkg/a/a_test.go declares PeerVerifierOption: only " + peerVerifierHome + " declares it",
	}, got)

	write(peerVerifierHome, "package xkms\n")
	got, err = peerVerifierProblemsUnder(root)
	require.NoError(t, err)
	assert.Contains(t, got, peerVerifierHome+" no longer declares PeerAttestationVerifier")
}

// peerVerifierProblemsUnder reports the problems of every Go file under root.
// As the go tool does, it skips hidden (".") and "_"-prefixed directories, and
// also vendor, node_modules and testdata. A root without peerVerifierHome is
// an error.
func peerVerifierProblemsUnder(root string) ([]string, error) {
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(peerVerifierHome))); err != nil {
		return nil, err
	}
	var problems []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") ||
				name == "vendor" || name == "node_modules" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		// A file that never spells a name cannot declare it: only the
		// others are parsed.
		if rel != peerVerifierHome && !slices.ContainsFunc(peerVerifierNames, func(name string) bool {
			return bytes.Contains(src, []byte(name))
		}) {
			return nil
		}
		found, err := peerVerifierProblemsOf(rel, src)
		problems = append(problems, found...)
		return err
	})
	return problems, err
}

// peerVerifierProblemsOf reports each package-level declaration of a peer
// verifier name in the Go source src of file (slash path relative to the
// repository root) that is not peerVerifierHome's re-export of the same name
// from goXKMSSDK, and each name peerVerifierHome does not declare.
func peerVerifierProblemsOf(file string, src []byte) ([]string, error) {
	parsed, err := parser.ParseFile(token.NewFileSet(), file, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	sdk, err := goXKMSSDKName(parsed)
	if err != nil {
		return nil, err
	}
	declared := map[string]bool{}
	var problems []string
	check := func(name string, value ast.Expr) {
		if !slices.Contains(peerVerifierNames, name) {
			return
		}
		declared[name] = true
		switch {
		case file != peerVerifierHome:
			problems = append(problems, file+" declares "+name+": only "+peerVerifierHome+" declares it")
		case !isSelectorOf(value, sdk, name):
			problems = append(problems, file+" declares "+name+" as something other than "+goXKMSSDK+"."+name)
		}
	}
	for _, decl := range parsed.Decls {
		switch decl := decl.(type) {
		case *ast.FuncDecl:
			if decl.Recv == nil {
				check(decl.Name.Name, nil)
			}
		case *ast.GenDecl:
			for _, spec := range decl.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					var aliased ast.Expr
					if spec.Assign.IsValid() {
						aliased = spec.Type
					}
					check(spec.Name.Name, aliased)
				case *ast.ValueSpec:
					for i, name := range spec.Names {
						var value ast.Expr
						if len(spec.Values) == len(spec.Names) {
							value = spec.Values[i]
						}
						check(name.Name, value)
					}
				}
			}
		}
	}
	if file == peerVerifierHome {
		for _, name := range peerVerifierNames {
			if !declared[name] {
				problems = append(problems, file+" no longer declares "+name)
			}
		}
	}
	return problems, nil
}

// goXKMSSDKName returns the name file uses for goXKMSSDK, or "" when it does
// not import it. The package's own name is xkms.
func goXKMSSDKName(file *ast.File) (string, error) {
	for _, spec := range file.Imports {
		imported, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return "", err
		}
		if imported != goXKMSSDK {
			continue
		}
		if spec.Name != nil {
			return spec.Name.Name, nil
		}
		return "xkms", nil
	}
	return "", nil
}

// isSelectorOf reports whether expr is exactly pkg.name.
func isSelectorOf(expr ast.Expr, pkg, name string) bool {
	selector, ok := expr.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != name {
		return false
	}
	ident, ok := selector.X.(*ast.Ident)
	return ok && pkg != "" && ident.Name == pkg
}
