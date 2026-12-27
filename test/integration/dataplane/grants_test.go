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

package dataplane_test

import (
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/apimodule"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/permscope"
	"github.com/jeremyhahn/go-quicbaas/test/integration/dataplane"
)

// composeModules registers the role grants the server composes at start: the
// go-quicbaas module's and the go-xkms module's.
func composeModules(t *testing.T) {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	_, err = apimodule.NewModule(func() service.QuicBaaS { return nil }, log)
	require.NoError(t, err)
	_, err = xkmssdk.NewServiceModule(func() *xkmssdk.XKMSService { return nil })
	require.NoError(t, err)
}

// coveredPermissions returns the registered permissions grant covers: itself,
// or every permission a wildcard matches. go-qrdb asks a grantor for each.
func coveredPermissions(grant qrdbsdk.Permission) []qrdbsdk.Permission {
	var covered []qrdbsdk.Permission
	for _, p := range qrdbsdk.AllPermissions() {
		if qrdbsdk.PermissionMatches(grant, p) {
			covered = append(covered, p)
		}
	}
	return covered
}

// TestRolePermissions_HeldByAdmin pins what the role tests grant to what the
// tenant's administrator holds, in its own tenant.
func TestRolePermissions_HeldByAdmin(t *testing.T) {
	composeModules(t)
	resolver, err := permscope.New()
	require.NoError(t, err)

	require.NotEmpty(t, dataplane.RolePermissions)
	for _, grant := range dataplane.RolePermissions {
		t.Run(grant, func(t *testing.T) {
			covered := coveredPermissions(qrdbsdk.Permission(grant))
			require.NotEmpty(t, covered, "%s covers no registered permission", grant)
			for _, p := range covered {
				require.True(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleAdmin, p),
					"admin does not hold %s, so it cannot grant %s", p, grant)
				scope, err := resolver.Scope(context.Background(), p)
				require.NoError(t, err)
				require.NotEqual(t, qrdbsdk.PermissionScopeCross, scope,
					"%s counts only in the system tenant", p)
			}
		})
	}
}

// TestPermissions_HeldByOperator pins the data-plane permissions to the
// built-in role the data-plane principal is bound to.
func TestPermissions_HeldByOperator(t *testing.T) {
	composeModules(t)

	require.NotEmpty(t, dataplane.Permissions)
	for _, p := range dataplane.Permissions {
		require.True(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleOperator, qrdbsdk.Permission(p)),
			"operator does not hold %s", p)
	}
}

// TestBatchExecute_NotHeldByAdmin shows why the principal has a built-in role:
// the tenant's administrator cannot grant a custom role batch:execute.
func TestBatchExecute_NotHeldByAdmin(t *testing.T) {
	composeModules(t)

	require.Contains(t, dataplane.Permissions, "batch:execute")
	require.False(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleAdmin, "batch:execute"))
}
