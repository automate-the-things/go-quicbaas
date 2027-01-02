//go:build mcp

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

package mcp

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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// permissionSeamLine is one line of the seam block: a resource and its actions.
var permissionSeamLine = regexp.MustCompile(`^//\s+([a-z0-9_]+): ([a-z0-9_]+(?:, [a-z0-9_]+)*)$`)

// checkPermissionSeams reads the seam block and the rows of
// qrdbToolExactMapping and qrdbToolPrefixMapping from src. It returns the
// listed "resource:action" pairs and one message for each fault: a seam block
// that is missing, repeated or unreadable, a pair listed twice, and a literal
// row the block does not cover.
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
		if !ok || len(row.Elts) != 2 {
			report("%s: row is neither a call nor a resource and action pair", name)
			return
		}
		resource, resourceOK := literal(row.Elts[0])
		action, actionOK := literal(row.Elts[1])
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
		if !ok || len(spec.Names) != 1 || len(spec.Values) != 1 {
			return true
		}
		if name := spec.Names[0].Name; name != "qrdbToolExactMapping" && name != "qrdbToolPrefixMapping" {
			return true
		}
		table, ok := spec.Values[0].(*ast.CompositeLit)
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
	if tables != 2 {
		report("found %d tool permission tables, want 2", tables)
	}
	return listed, problems
}

// TestPermissionLiterals_OnlyListedSeams keeps the tool permission tables from
// spelling a permission as text without a reason. A permission that has a
// constant is written with toolPerm; one that go-qrdb defines and does not
// export is a literal, and the seam block of the file lists it.
func TestPermissionLiterals_OnlyListedSeams(t *testing.T) {
	t.Parallel()

	t.Run("real tables", func(t *testing.T) {
		t.Parallel()

		src, err := os.ReadFile("authz_qrdb.go")
		require.NoError(t, err)

		listed, problems := checkPermissionSeams(string(src))
		assert.Empty(t, problems)
		require.NotEmpty(t, listed, "the seam block lists nothing; the checks below are vacuous")

		quicbaaspermission.Register()
		registered := make(map[string]struct{})
		for _, perm := range qrdbsdk.AllPermissions() {
			registered[string(perm)] = struct{}{}
		}
		for pair := range listed {
			assert.Containsf(t, registered, pair, "seam block lists %s, which nothing registers", pair)
		}
		for _, perm := range quicbaaspermission.All() {
			assert.NotContainsf(t, listed, string(perm),
				"seam block lists %s, which has a constant in pkg/permission", perm)
		}
	})

	const block = "// seam: no constant.\n//   kv: get, put\n//   keys: sign\n\n"
	tables := func(exact, prefix string) string {
		return "var qrdbToolExactMapping = map[string]qrdbToolResource{\n" + exact + "\n}\n\n" +
			"var qrdbToolPrefixMapping = map[string]qrdbToolResource{\n" + prefix + "\n}\n"
	}
	const listedRow = `"kv_get": {"kv", "get"},`

	cases := []struct {
		name string
		src  string
		want []string
	}{
		{"listed literal in each table", block + tables(listedRow, `"keys_": {"keys", "sign"},`), nil},
		{"toolPerm row", block + tables(`"a": toolPerm(qrdbsdk.PermissionTenantsCreate),`, ""), nil},
		{"listed pair no row uses", block + tables("", ""), nil},
		{
			"unlisted literal in the exact table", block + tables(`"a": {"kv", "delete"},`, listedRow),
			[]string{"a: kv:delete is a literal the seam block does not list"},
		},
		{
			"unlisted literal in the prefix table", block + tables(listedRow, `"b_": {"keys", "wrap"},`),
			[]string{"b_: keys:wrap is a literal the seam block does not list"},
		},
		{
			"missing seam block", tables(listedRow, ""),
			[]string{"no seam block", "kv_get: kv:get is a literal the seam block does not list"},
		},
		{"second seam block", block + block + tables(listedRow, ""), []string{"second seam block"}},
		{
			"unreadable seam line", "// seam: no constant.\n//   kv: get\n//   keys sign\n\n" + tables(listedRow, ""),
			[]string{`unreadable seam line "//   keys sign"`},
		},
		{
			"duplicate pair", "// seam: no constant.\n//   kv: get\n//   kv: get\n\n" + tables(listedRow, ""),
			[]string{"kv:get is listed twice"},
		},
		{
			"resource is not a literal", block + tables(`"a": {res, "get"},`, ""),
			[]string{"a: resource or action is not a string literal"},
		},
		{
			"action is not a literal", block + tables("", `"a": {"kv", "g" + "et"},`),
			[]string{"a: resource or action is not a string literal"},
		},
		{"missing tables", block, []string{"found 0 tool permission tables, want 2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, problems := checkPermissionSeams("package mcp\n\n" + tc.src)
			assert.Equal(t, tc.want, problems)
		})
	}
}

// TestMCPPermissions_ConstantRowsKeepTheirGrant pins the permission of the
// tools whose row names a constant, or a pkg/authzmap operation, in place of
// the text it once spelled.
func TestMCPPermissions_ConstantRowsKeepTheirGrant(t *testing.T) {
	t.Parallel()

	for tool, want := range map[string]string{
		"quicbaas_iam_federation_linkaccount": "federation:link",
		"quicbaas_iam_policy_create":          "iam_policies:create",
		"quicbaas_iam_policy_update":          "iam_policies:update",
		"quicbaas_iam_policy_test":            "iam_policies:test",
		"quicbaas_iam_policy_validate":        "iam_policies:test",
		"quicbaas_iam_audit_delete":           "audit_events:delete",
	} {
		resource, action, ok := getToolQRDBPermission(tool)
		require.Truef(t, ok, "tool %s has no permission", tool)
		assert.Equalf(t, want, resource+":"+action, "tool %s", tool)
	}
}
