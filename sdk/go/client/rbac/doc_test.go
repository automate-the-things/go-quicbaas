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

package rbac

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"regexp"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPackageDoc_NamesOnlyWhatTheClientHas reads the package documentation
// and checks each operation it lists or calls against the Client interface,
// and each request type of its examples against the package.
func TestPackageDoc_NamesOnlyWhatTheClientHas(t *testing.T) {
	fset := token.NewFileSet()
	docFile, err := parser.ParseFile(fset, "doc.go", nil, parser.ParseComments)
	require.NoError(t, err)
	require.NotNil(t, docFile.Doc)
	doc := docFile.Doc.Text()

	clientFile, err := parser.ParseFile(fset, "client.go", nil, 0)
	require.NoError(t, err)
	declared := map[string]bool{}
	ast.Inspect(clientFile, func(n ast.Node) bool {
		switch d := n.(type) {
		case *ast.TypeSpec:
			declared[d.Name.Name] = true
		case *ast.FuncDecl:
			if d.Recv == nil {
				declared[d.Name.Name] = true
			}
		}
		return true
	})

	var methods []string
	client := reflect.TypeFor[Client]()
	for i := range client.NumMethod() {
		methods = append(methods, client.Method(i).Name)
	}

	listed := submatches(`(?m)^\s*- (\w+):`, doc)
	slices.Sort(listed)
	assert.Equal(t, methods, listed, "the listed operations are not the client's")

	called := submatches(`\bclient\.(\w+)\(`, doc)
	require.NotEmpty(t, called)
	for _, name := range called {
		assert.Contains(t, methods, name, "an example calls a method the client does not have")
	}

	used := submatches(`\brbac\.(\w+)`, doc)
	require.NotEmpty(t, used)
	for _, name := range used {
		assert.True(t, declared[name], "an example uses rbac.%s, which the package does not declare", name)
	}
}

// submatches returns the first group of every match of pattern in text.
func submatches(pattern, text string) []string {
	var names []string
	for _, match := range regexp.MustCompile(pattern).FindAllStringSubmatch(text, -1) {
		names = append(names, match[1])
	}
	return names
}
