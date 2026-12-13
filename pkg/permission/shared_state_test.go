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

package permission

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/permscope"
)

// The SPEC row multi-tenancy (#1656): operations on state every tenant
// shares need a cross-tenant permission that the Security Officer alone
// holds.
func TestSharedState_PermissionIsCrossTenantAndTheSecurityOfficersAlone(t *testing.T) {
	var c *contribution
	for i := range contributions {
		if contributions[i].permission == SharedStateManage {
			c = &contributions[i]
		}
	}
	require.NotNil(t, c, "%s is not contributed", SharedStateManage)
	assert.Equal(t, scopeCross, c.scope, "operations on shared state reach every tenant")
	assert.Equal(t, dutyGovernance, c.duty, "the Security Officer may hold only governance")
	assert.Equal(t, []string{qrdbsdk.PermissionRoleSO}, c.roles)

	Register()
	assert.True(t, qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleSO, SharedStateManage))
	for _, role := range []string{
		qrdbsdk.PermissionRoleAdmin,
		qrdbsdk.PermissionRoleOperator,
		qrdbsdk.PermissionRoleUser,
		qrdbsdk.PermissionRoleAuditor,
	} {
		assert.Falsef(t, qrdbsdk.HasPermissionRoleGrant(role, SharedStateManage),
			"%s holds %s; only the Security Officer may", role, SharedStateManage)
	}

	resolver, err := permscope.New()
	require.NoError(t, err)
	got, err := resolver.Scope(context.Background(), SharedStateManage)
	require.NoError(t, err)
	assert.Equal(t, qrdbsdk.PermissionScopeCross, got)
}

// Placement alone does not keep shared_state:manage with the Security
// Officer: first boot seeds the standard-posture system Owner with every
// registered permission. SecurityOfficerOnly names the permissions the
// authorization decision reserves for the Security Officer role.
func TestSecurityOfficerOnly_NamesSharedStateManageAlone(t *testing.T) {
	assert.True(t, SecurityOfficerOnly(SharedStateManage))
	for _, p := range []qrdbsdk.Permission{WorkerImageRefresh, AuditDelete, "kv:put", "admin:capabilities"} {
		assert.Falsef(t, SecurityOfficerOnly(p), "%s is not reserved for the Security Officer", p)
	}
	for _, c := range contributions {
		if c.securityOfficerOnly {
			assert.Equalf(t, []string{qrdbsdk.PermissionRoleSO}, c.roles,
				"%s is reserved for the Security Officer, so no other role may be placed on it", c.permission)
		}
	}
}
