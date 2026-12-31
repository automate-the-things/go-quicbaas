// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package secrets

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestMocksAreDeclaredOnlyInTestFiles fails for a mock type in a file that is
// compiled into the package itself, whatever build tag that file carries.
func TestMocksAreDeclaredOnlyInTestFiles(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)

	parsed := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		parsed++
		ast.Inspect(src, func(n ast.Node) bool {
			spec, ok := n.(*ast.TypeSpec)
			if ok && strings.Contains(strings.ToLower(spec.Name.Name), "mock") {
				t.Errorf("%s declares %s; a mock belongs in a _test.go file", file, spec.Name.Name)
			}
			return true
		})
	}
	require.NotZero(t, parsed, "no source file was read")
}
