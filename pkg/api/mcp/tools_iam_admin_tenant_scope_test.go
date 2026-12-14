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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// The MCP get, update and delete assignment tools reach the AdminManager's
// caller-scoped methods: another tenant's assignment answers not-found and is
// left as it was (#2745).
func TestExecuteIAMAdminAssignment_OtherTenantNotFound(t *testing.T) {
	mock := newAdminMockWithManager(t)
	reg := &ToolRegistry{service: mock, logger: newTestLogger(t)}

	seeded, err := mock.adminMgr.CreateAssignment(sysCtx(), iam.CreateAdminAssignmentOptions{
		UserID:    50002,
		AdminRole: iam.AdminRoleUserAdmin,
		TenantIDs: []string{"tenant-b"},
		GrantedBy: "seed",
	})
	require.NoError(t, err)
	callerA := tenantctx.WithTenant(context.Background(), "tenant-a")

	_, err = reg.executeIAMAdminAssignmentGet(callerA, map[string]interface{}{"assignment_id": seeded.ID})
	assert.ErrorIs(t, err, iam.ErrAdminAssignmentNotFound)

	_, err = reg.executeIAMAdminAssignmentUpdate(callerA, map[string]interface{}{
		"assignment_id": seeded.ID,
		"active":        false,
	})
	assert.ErrorIs(t, err, iam.ErrAdminAssignmentNotFound)

	_, err = reg.executeIAMAdminAssignmentDelete(callerA, map[string]interface{}{"assignment_id": seeded.ID})
	assert.ErrorIs(t, err, iam.ErrAdminAssignmentNotFound)

	after, err := mock.adminMgr.GetAssignment(sysCtx(), seeded.ID)
	require.NoError(t, err)
	assert.True(t, after.Active)
	assert.Equal(t, []string{"tenant-b"}, after.TenantIDs)

	// The owning tenant reaches it.
	_, err = reg.executeIAMAdminAssignmentGet(tenantctx.WithTenant(context.Background(), "tenant-b"),
		map[string]interface{}{"assignment_id": seeded.ID})
	require.NoError(t, err)
}

// Impersonation start names the tenant it acts in, as REST and gRPC require,
// and a tenant caller may name only its own (#2745).
func TestExecuteIAMImpersonationStart_TenantScope(t *testing.T) {
	mock := newAdminMockWithManager(t)
	reg := &ToolRegistry{service: mock, logger: newTestLogger(t)}

	_, err := reg.executeIAMImpersonationStart(tenantctx.WithSystem(mcpCtxWithActor(50100)), map[string]interface{}{
		"target_user_id": "10001",
		"reason":         "support",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tenant_id")

	_, err = reg.executeIAMImpersonationStart(tenantctx.WithTenant(mcpCtxWithActor(50100), "tenant-a"), map[string]interface{}{
		"target_user_id": "10001",
		"tenant_id":      "tenant-b",
		"reason":         "support",
	})
	requireMCPForbidden(t, err)

	sessions, err := mock.adminMgr.GetActiveImpersonations(sysCtx(), 50100)
	require.NoError(t, err)
	assert.Empty(t, sessions)
}
