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
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mcpAdminToolRESTTwin names, for every MCP IAM admin and impersonation tool,
// its REST twin's "VERB path" as it appears in the frozen REST route
// permission golden.
var mcpAdminToolRESTTwin = map[string]string{
	"quicbaas_iam_impersonation_start": "POST /api/v1/admin/impersonation/start",
	"quicbaas_iam_impersonation_end":   "POST /api/v1/admin/impersonation/{session_id}/end",
	// The tool takes admin_user_id and lists that admin's sessions.
	"quicbaas_iam_impersonation_list":      "GET /api/v1/admin/users/{user_id}/impersonations",
	"quicbaas_iam_admin_assignment_create": "POST /api/v1/admin/assignments/",
	"quicbaas_iam_admin_assignment_update": "PUT /api/v1/admin/assignments/{assignment_id}",
	"quicbaas_iam_admin_assignment_delete": "DELETE /api/v1/admin/assignments/{assignment_id}",
	"quicbaas_iam_admin_assignment_get":    "GET /api/v1/admin/assignments/{assignment_id}",
	"quicbaas_iam_admin_assignment_list":   "GET /api/v1/admin/assignments/",
	"quicbaas_iam_admin_check_permission":  "POST /api/v1/admin/check-permission",
}

// restRouteGoldenGrants reads the frozen REST route permission golden and
// returns its "VERB path" to "resource:action" entries. Lines whose third
// field is not "permission" are skipped.
func restRouteGoldenGrants(t *testing.T) map[string]string {
	t.Helper()
	data, err := os.ReadFile("../rest/testdata/route_permissions.golden")
	require.NoError(t, err)
	grants := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 4 || fields[2] != "permission" {
			continue
		}
		grants[fields[0]+" "+fields[1]] = fields[3]
	}
	require.NotEmpty(t, grants, "the route permission golden has no permission lines")
	return grants
}

// TestMCPPermissions_AdminToolsMatchRESTTwin pins every MCP IAM admin and
// impersonation tool to the frozen grant of its REST twin, so a new admin
// tool without a twin, or a drifted mapping, fails here.
func TestMCPPermissions_AdminToolsMatchRESTTwin(t *testing.T) {
	t.Parallel()

	golden := restRouteGoldenGrants(t)
	registered := make(map[string]bool)
	for _, name := range registeredToolNames(t) {
		registered[name] = true
		if strings.HasPrefix(name, "quicbaas_iam_admin_") || strings.HasPrefix(name, "quicbaas_iam_impersonation_") {
			_, ok := mcpAdminToolRESTTwin[name]
			assert.Truef(t, ok, "MCP tool %q has no REST twin in mcpAdminToolRESTTwin", name)
		}
	}

	for tool, route := range mcpAdminToolRESTTwin {
		if !assert.Truef(t, registered[tool], "MCP tool %q is not registered", tool) {
			continue
		}
		restGrant, ok := golden[route]
		if !assert.Truef(t, ok, "tool %q: REST route %q has no permission line in the golden", tool, route) {
			continue
		}
		resource, action, mapped := getToolQRDBPermission(tool)
		if !assert.Truef(t, mapped, "tool %q has no qrdb permission mapping; its REST twin %s takes %s", tool, route, restGrant) {
			continue
		}
		mcpGrant := resource + ":" + action
		assert.Equalf(t, restGrant, mcpGrant,
			"tool %q takes %s but its REST twin %s takes %s", tool, mcpGrant, route, restGrant)
	}
}
