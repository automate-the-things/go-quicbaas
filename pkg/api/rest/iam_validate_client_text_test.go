//go:build rest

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

package rest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestInvalidClientCredentialsTextHasOneSource proves the text a client reads
// as "this pair is not valid" is written by ValidateClient and nowhere else in
// the REST server: every IAM 401 carries the same "unauthorized" code, so a
// second writer would make a refused login read as a verdict on the pair.
func TestInvalidClientCredentialsTextHasOneSource(t *testing.T) {
	const text = "invalid client credentials"
	names, err := filepath.Glob("*.go")
	require.NoError(t, err)
	require.NotEmpty(t, names)

	var writers []string
	files := token.NewFileSet()
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(files, name, nil, 0)
		require.NoError(t, err)
		for _, decl := range file.Decls {
			writer := "a declaration"
			if fn, ok := decl.(*ast.FuncDecl); ok {
				writer = fn.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if ok && lit.Kind == token.STRING && strings.Contains(strings.ToLower(lit.Value), text) {
					writers = append(writers, writer)
				}
				return true
			})
		}
	}
	assert.Equal(t, []string{"ValidateClient"}, writers)
}

// TestInvalidClientCodeHasOneIAMSource proves the IAM error a client reads as
// "this pair is not valid" (invalid_client in the IAM error format) is written
// by ValidateClient and nowhere else in the REST server. The OAuth2 endpoints
// answer invalid_client in their own format, on their own routes.
func TestInvalidClientCodeHasOneIAMSource(t *testing.T) {
	names, err := filepath.Glob("*.go")
	require.NoError(t, err)
	require.NotEmpty(t, names)

	var writers []string
	files := token.NewFileSet()
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(files, name, nil, 0)
		require.NoError(t, err)
		for _, decl := range file.Decls {
			writer := "a declaration"
			if fn, ok := decl.(*ast.FuncDecl); ok {
				writer = fn.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) == 0 {
					return true
				}
				fun, ok := call.Fun.(*ast.Ident)
				if !ok || fun.Name != "NewIAMAPIError" {
					return true
				}
				if code, ok := call.Args[0].(*ast.Ident); ok && code.Name == "ErrInvalidClient" {
					writers = append(writers, writer)
				}
				if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING && strings.Contains(lit.Value, ErrInvalidClient) {
					writers = append(writers, writer)
				}
				return true
			})
		}
	}
	assert.Equal(t, []string{"ValidateClient"}, writers)
}
