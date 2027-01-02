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
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// permissionSeamLine is one line of the seam block: a resource and its actions.
var permissionSeamLine = regexp.MustCompile(`^//\s+([a-z0-9_]+): ([a-z0-9_]+(?:, [a-z0-9_]+)*)$`)

// checkPermissionSeams reads the seam block and the rows of
// frozenRoutePermissions from src. It returns the listed "resource:action"
// pairs and one message for each fault: a seam block that is missing, repeated
// or unreadable, a pair listed twice, and a literal row the block does not
// cover.
func checkPermissionSeams(src string) (listed map[string]struct{}, problems []string) {
	listed = make(map[string]struct{})
	report := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}

	file, err := parser.ParseFile(token.NewFileSet(), "table.go", src, parser.ParseComments)
	if err != nil {
		report("parse: %v", err)
		return listed, problems
	}

	blocks := 0
	for _, group := range file.Comments {
		if !strings.HasPrefix(group.List[0].Text, "// seam:") {
			continue
		}
		blocks++
		if blocks > 1 {
			report("second seam block")
			continue
		}
		for _, line := range group.List[1:] {
			m := permissionSeamLine.FindStringSubmatch(line.Text)
			if m == nil {
				report("unreadable seam line %q", line.Text)
				continue
			}
			for _, action := range strings.Split(m[2], ", ") {
				pair := m[1] + ":" + action
				if _, dup := listed[pair]; dup {
					report("%s is listed twice", pair)
				}
				listed[pair] = struct{}{}
			}
		}
	}
	if blocks == 0 {
		report("no seam block")
	}

	literal := func(e ast.Expr) (string, bool) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return "", false
		}
		text, err := strconv.Unquote(lit.Value)
		return text, err == nil
	}
	checkRow := func(name string, value ast.Expr) {
		if _, call := value.(*ast.CallExpr); call {
			return
		}
		row, ok := value.(*ast.CompositeLit)
		if !ok {
			report("%s: row is neither a call nor a literal", name)
			return
		}
		fields := make(map[string]ast.Expr)
		for _, elt := range row.Elts {
			kv, keyed := elt.(*ast.KeyValueExpr)
			if !keyed {
				report("%s: row has a field without a name", name)
				return
			}
			if key, ident := kv.Key.(*ast.Ident); ident {
				fields[key.Name] = kv.Value
			}
		}
		if auth, ident := fields["auth"].(*ast.Ident); !ident || auth.Name != "RouteAuthPermission" {
			return
		}
		resource, resourceOK := literal(fields["resource"])
		action, actionOK := literal(fields["action"])
		if !resourceOK || !actionOK {
			report("%s: resource or action is not a string literal", name)
			return
		}
		if _, ok := listed[resource+":"+action]; !ok {
			report("%s: %s:%s is a literal the seam block does not list", name, resource, action)
		}
	}

	tables := 0
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || len(spec.Names) != 1 || len(spec.Values) != 1 || spec.Names[0].Name != "frozenRoutePermissions" {
			return true
		}
		value := spec.Values[0]
		// The table is the argument of withSharedIAMPermissions, which adds the
		// in-tenant IAM routes of pkg/authzmap to it.
		if call, wrapped := value.(*ast.CallExpr); wrapped && len(call.Args) == 1 {
			if fn, ident := call.Fun.(*ast.Ident); ident && fn.Name == "withSharedIAMPermissions" {
				value = call.Args[0]
			}
		}
		table, ok := value.(*ast.CompositeLit)
		if !ok {
			return true
		}
		tables++
		for _, elt := range table.Elts {
			kv, keyed := elt.(*ast.KeyValueExpr)
			if !keyed {
				report("table has a row without a key")
				continue
			}
			name, isLiteral := literal(kv.Key)
			if !isLiteral {
				name = "row with a computed key"
			}
			checkRow(name, kv.Value)
		}
		return false
	})
	if tables != 1 {
		report("found %d frozenRoutePermissions tables, want 1", tables)
	}
	return listed, problems
}

// TestPermissionLiterals_OnlyListedSeams keeps the frozen route table from
// spelling a permission as text without a reason. A permission that has a
// constant is written with permEntry; one that go-qrdb defines and does not
// export is a literal, and the seam block of the file lists it.
func TestPermissionLiterals_OnlyListedSeams(t *testing.T) {
	t.Parallel()

	t.Run("real table", func(t *testing.T) {
		t.Parallel()

		src, err := os.ReadFile("routes_permissions_generated.go")
		require.NoError(t, err)

		listed, problems := checkPermissionSeams(string(src))
		assert.Empty(t, problems)
		require.NotEmpty(t, listed, "the seam block lists nothing; the checks below are vacuous")

		registered := registeredPermissionSet(t)
		for pair := range listed {
			assert.Containsf(t, registered, pair, "seam block lists %s, which nothing registers", pair)
		}
		for _, perm := range quicbaaspermission.All() {
			assert.NotContainsf(t, listed, string(perm),
				"seam block lists %s, which has a constant in pkg/permission", perm)
		}
	})

	const block = "// seam: no constant.\n//   kv: get, put\n//   keys: sign\n\n"
	table := func(rows string) string {
		return "var frozenRoutePermissions = map[string]frozenPermission{\n" + rows + "\n}\n"
	}
	wrapped := func(rows string) string {
		return "var frozenRoutePermissions = withSharedIAMPermissions(map[string]frozenPermission{\n" + rows + "\n})\n"
	}
	const listedRow = `"GET /kv": {auth: RouteAuthPermission, resource: "kv", action: "get"},`

	cases := []struct {
		name string
		src  string
		want []string
	}{
		{"listed literal", block + table(listedRow), nil},
		{"permEntry row", block + table(`"GET /a": permEntry(qrdbsdk.PermissionTenantsCreate),`), nil},
		{"public row", block + table(`"GET /a": {auth: RouteAuthPublic, resource: "x", action: "y"},`), nil},
		{"listed pair no row uses", block + table(""), nil},
		{
			"unlisted literal", block + table(`"GET /a": {auth: RouteAuthPermission, resource: "kv", action: "delete"},`),
			[]string{"GET /a: kv:delete is a literal the seam block does not list"},
		},
		{
			"missing seam block", table(listedRow),
			[]string{"no seam block", "GET /kv: kv:get is a literal the seam block does not list"},
		},
		{"second seam block", block + block + table(listedRow), []string{"second seam block"}},
		{
			"unreadable seam line", "// seam: no constant.\n//   kv: get\n//   keys sign\n\n" + table(listedRow),
			[]string{`unreadable seam line "//   keys sign"`},
		},
		{
			"duplicate pair", "// seam: no constant.\n//   kv: get\n//   kv: get\n\n" + table(listedRow),
			[]string{"kv:get is listed twice"},
		},
		{
			"resource is not a literal", block + table(`"GET /a": {auth: RouteAuthPermission, resource: res, action: "get"},`),
			[]string{"GET /a: resource or action is not a string literal"},
		},
		{
			"action is not a literal", block + table(`"GET /a": {auth: RouteAuthPermission, resource: "kv", action: "g" + "et"},`),
			[]string{"GET /a: resource or action is not a string literal"},
		},
		{"listed literal in the wrapped table", block + wrapped(listedRow), nil},
		{
			"unlisted literal in the wrapped table", block + wrapped(`"GET /a": {auth: RouteAuthPermission, resource: "kv", action: "delete"},`),
			[]string{"GET /a: kv:delete is a literal the seam block does not list"},
		},
		{
			"table wrapped by another function", block + "var frozenRoutePermissions = other(map[string]frozenPermission{})\n",
			[]string{"found 0 frozenRoutePermissions tables, want 1"},
		},
		{"missing table", block, []string{"found 0 frozenRoutePermissions tables, want 1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, problems := checkPermissionSeams("package rest\n\n" + tc.src)
			assert.Equal(t, tc.want, problems)
		})
	}
}
