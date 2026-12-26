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

//go:build integration

package iam_test

import (
	"strings"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// rolesCreateRefusal is the text of go-qrdb's refusal of an identity that
// does not hold roles:create.
const rolesCreateRefusal = "cannot create on roles"

// TestAuthzRoleReconcileAsTenantAdmin runs `iam role reconcile` on every
// transport as a tenant's own admin. The reconcile is the security officer's:
// go-qrdb gives roles:create to that role and not to the Admin role, so every
// network transport must refuse the tenant admin. A success there is a fault.
//
// The refusals differ because the transports ask for different permissions:
//
//   - REST and QUIC share one route, which takes tenants:create. Only the
//     system tenant may use that grant, so a tenant's admin is refused as a
//     caller from outside the system tenant.
//   - gRPC, the Unix socket and MCP take roles:create, which the admin does
//     not hold.
//
// Embedded is not an authorization boundary: the CLI starts a fresh node in
// its own process for each command, with no other tenant and no signed-in
// admin. That row reconciles the node's system tenant, which succeeds and
// changes nothing because the node reconciled its roles when it started.
func TestAuthzRoleReconcileAsTenantAdmin(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	// Provision once in the parent; each transport reuses the cached tenant
	// admin session and acts in the tenant as that tenant's own admin.
	iamCLITenantAdmin(t, tenantID)

	type transportRow struct {
		name    string
		address string
		// refusal is the text the transport must refuse with; empty means
		// the reconcile succeeds.
		refusal string
	}

	var rows []transportRow
	for _, proto := range getAllProtocolConfigs() {
		refusal := rolesCreateRefusal
		if proto.name == getRESTProtocolConfig().name || proto.name == getQUICProtocolConfig().name {
			refusal = crossScopeRefusal
		}
		rows = append(rows, transportRow{name: proto.name, address: proto.address, refusal: refusal})
	}
	rows = append(rows,
		transportRow{name: "mcp", address: helpers.GetMCPEndpoints()[0], refusal: rolesCreateRefusal},
		// Embedded dials nothing, but the CLI checks that --address is well
		// formed on every transport, so the row needs a host and a port.
		transportRow{name: "embedded", address: "embedded:1"},
	)

	// The rows run one after another: their contexts share the CLI token file.
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			if row.refusal == "" {
				requireEmbeddedRoleReconcileUnchanged(t, row.name, row.address)
				return
			}

			cli := newIAMCLITenantSessionContextFor(t, tenantID, row.name, row.address)
			stderr, err := cli.runExpectError("iam", "role", "reconcile", "--tenant", tenantID)
			require.Error(t, err, "[%s] a tenant admin's role reconcile must be refused: %s", row.name, stderr)
			require.Contains(t, stderr, row.refusal,
				"[%s] the role reconcile was not refused for the expected permission: %s", row.name, stderr)
			if row.name != "mcp" {
				require.True(t, strings.Contains(stderr, "PermissionDenied") || strings.Contains(stderr, "FORBIDDEN"),
					"[%s] the role reconcile should be refused with PermissionDenied or FORBIDDEN: %s", row.name, stderr)
			}
		})
	}
}

// requireEmbeddedRoleReconcileUnchanged reconciles the system tenant of the
// node the embedded CLI starts and asserts that no role changed.
func requireEmbeddedRoleReconcileUnchanged(t *testing.T, transport, address string) {
	t.Helper()

	cli := newIAMCLITestContext(t, transport, address, qrdbsdk.SystemTenantID)
	// The command boots a node before it answers.
	cli.timeout = 2 * time.Minute

	stdout, err := cli.run("iam", "role", "reconcile", "--tenant", qrdbsdk.SystemTenantID)
	require.NoError(t, err, "[%s] the system tenant's role reconcile should succeed", transport)

	var result struct {
		TenantID string `json:"tenant_id"`
		Changed  *bool  `json:"changed"`
	}
	require.NoError(t, cli.unmarshalJSON(stdout, &result), "[%s] role reconcile should print JSON: %s", transport, stdout)
	require.Equal(t, qrdbsdk.SystemTenantID, result.TenantID,
		"[%s] role reconcile should name the system tenant: %s", transport, stdout)
	require.NotNil(t, result.Changed, "[%s] role reconcile should report whether it changed a role: %s", transport, stdout)
	require.False(t, *result.Changed,
		"[%s] the node reconciled its roles when it started, so nothing should change: %s", transport, stdout)
}
