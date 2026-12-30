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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// redirectErrorName is the one exported name of the credential redirect
// refusal, and redirectErrorFile the one file under sdk/go that declares it.
const (
	redirectErrorName = "ErrInsecureRedirect"
	redirectErrorFile = "transport/credential_redirect.go"
)

// TestRedirectErrorDeclaredOnce checks that sdk/go declares
// transport.ErrInsecureRedirect and no second ErrInsecureRedirect: callers
// match a refused redirect by the shared name on every transport (#4395).
func TestRedirectErrorDeclaredOnce(t *testing.T) {
	found, err := filesDeclaring(filepath.Join(repoRoot, "sdk", "go"), redirectErrorName)
	require.NoError(t, err)
	assert.Equal(t, []string{redirectErrorFile}, found,
		"sdk/go declares %s once, in %s; use transport.%s elsewhere",
		redirectErrorName, redirectErrorFile, redirectErrorName)
}

func TestFilesDeclaring(t *testing.T) {
	root := t.TempDir()
	for name, src := range map[string]string{
		"a/var.go":         "package a\n\nvar ErrX = 1\n",
		"b/group.go":       "package b\n\nvar (\n\tother = 1\n\ty, ErrX = 2, 3\n)\n",
		"c/const.go":       "package c\n\nconst ErrX = 1\n",
		"d/type.go":        "package d\n\ntype ErrX struct{}\n",
		"e/func.go":        "package e\n\nfunc ErrX() {}\n",
		"f/tagged.go":      "//go:build never\n\npackage f\n\nvar ErrX = 1\n",
		"g/twice.go":       "package g\n\nvar ErrX = 1\n\nconst ErrX = 1\n",
		"h/use.go":         "package h\n\nimport \"a\"\n\n// ErrX is named here.\nvar Y = a.ErrX\n",
		"i/local.go":       "package i\n\nfunc f() { var ErrX = 1; _ = ErrX }\n",
		"j/method.go":      "package j\n\ntype T struct{}\n\nfunc (T) ErrX() {}\n",
		"k/testdata/in.go": "package in\n\nvar ErrX = 1\n",
		"l/note.txt":       "var ErrX = 1\n",
	} {
		file := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
		require.NoError(t, os.WriteFile(file, []byte(src), 0o600))
	}
	found, err := filesDeclaring(root, "ErrX")
	require.NoError(t, err)
	assert.Equal(t, []string{
		"a/var.go", "b/group.go", "c/const.go", "d/type.go", "e/func.go",
		"f/tagged.go", "g/twice.go", "g/twice.go",
	}, found)

	require.NoError(t, os.WriteFile(filepath.Join(root, "broken.go"), []byte("package"), 0o600))
	_, err = filesDeclaring(root, "ErrX")
	require.Error(t, err, "a file that does not parse must fail the gate")
}

// filesDeclaring returns, in walk order, the slash-separated path relative to
// root of each Go file that declares name at package level, once per
// declaration. Build tags are not evaluated, so a tagged file counts too.
func filesDeclaring(root, name string) ([]string, error) {
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" || d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		for _, ident := range packageLevelNames(file) {
			if ident.Name == name {
				found = append(found, filepath.ToSlash(rel))
			}
		}
		return nil
	})
	return found, err
}

// packageLevelNames returns the identifiers file declares at package level:
// its variables, constants, types and functions, not its methods.
func packageLevelNames(file *ast.File) []*ast.Ident {
	var names []*ast.Ident
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				names = append(names, d.Name)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch sp := spec.(type) {
				case *ast.ValueSpec:
					names = append(names, sp.Names...)
				case *ast.TypeSpec:
					names = append(names, sp.Name)
				}
			}
		}
	}
	return names
}
