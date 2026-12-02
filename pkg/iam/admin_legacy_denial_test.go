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

package iam

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAdminManager_CheckPermission_LegacyDeniedNameStillDenies pins that an
// admin assignment stored before the audit delete permission was renamed
// (from "audit:delete" to "audit_events:delete") keeps its denial, and that
// the old name never grants the renamed permission.
func TestAdminManager_CheckPermission_LegacyDeniedNameStillDenies(t *testing.T) {
	manager, _ := createTestAdminManager(t)
	ctx := context.Background()

	// A stored record from before the rename, as it loads from storage.
	var stored AdminAssignment
	require.NoError(t, json.Unmarshal([]byte(`{"denied_permissions":["audit:delete"]}`), &stored))
	require.Equal(t, []AdminPermission{"audit:delete"}, stored.DeniedPermissions)

	const deniedUser uint64 = 41001
	const controlUser uint64 = 41002
	const legacyGrantUser uint64 = 41003

	_, err := manager.CreateAssignment(ctx, CreateAdminAssignmentOptions{
		UserID:            deniedUser,
		AdminRole:         AdminRoleSuperAdmin,
		DeniedPermissions: stored.DeniedPermissions,
		GrantedBy:         "system",
	})
	require.NoError(t, err)

	_, err = manager.CreateAssignment(ctx, CreateAdminAssignmentOptions{
		UserID:    controlUser,
		AdminRole: AdminRoleSuperAdmin,
		GrantedBy: "system",
	})
	require.NoError(t, err)

	_, err = manager.CreateAssignment(ctx, CreateAdminAssignmentOptions{
		UserID:      legacyGrantUser,
		AdminRole:   AdminRoleUserAdmin,
		Permissions: []AdminPermission{"audit:delete"},
		GrantedBy:   "system",
	})
	require.NoError(t, err)

	resp, err := manager.CheckPermission(ctx, &AdminCheckRequest{UserID: deniedUser, Permission: PermAuditDelete})
	require.NoError(t, err)
	assert.False(t, resp.Allowed, "a denial stored under the old name must still deny")

	resp, err = manager.CheckPermission(ctx, &AdminCheckRequest{UserID: controlUser, Permission: PermAuditDelete})
	require.NoError(t, err)
	assert.True(t, resp.Allowed, "a super_admin without the denial is allowed")

	resp, err = manager.CheckPermission(ctx, &AdminCheckRequest{UserID: legacyGrantUser, Permission: PermAuditDelete})
	require.NoError(t, err)
	assert.False(t, resp.Allowed, "the old name must never grant the renamed permission")
}
