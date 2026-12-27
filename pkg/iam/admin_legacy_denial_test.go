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
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestAdminManager_CheckPermission_LegacyDeniedNameStillDenies pins that an
// admin assignment stored before the audit delete permission was renamed
// (from "audit:delete" to "audit_events:delete") keeps its denial, and that
// the old name never grants the renamed permission.
func TestAdminManager_CheckPermission_LegacyDeniedNameStillDenies(t *testing.T) {
	manager, _ := createTestAdminManager(t)
	ctx := tenantctx.WithSystem(context.Background())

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

// orderedAdminStorage returns a user's assignments in a fixed order, so a
// test can visit the granting assignment before or after the denying one;
// MemoryAdminStorage iterates a map and gives no order.
type orderedAdminStorage struct {
	*MemoryAdminStorage
	reverse bool
}

func (s *orderedAdminStorage) GetUserAssignments(ctx context.Context, userID uint64) ([]*AdminAssignment, error) {
	out, err := s.MemoryAdminStorage.GetUserAssignments(ctx, userID)
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		// The granting assignment has no denials.
		iGrants := len(out[i].DeniedPermissions) == 0
		if s.reverse {
			return !iGrants && len(out[j].DeniedPermissions) == 0
		}
		return iGrants && len(out[j].DeniedPermissions) != 0
	})
	return out, nil
}

// TestAdminManager_CheckPermission_DenialWinsAcrossAssignments: a denial on
// any applicable assignment denies, whichever order storage returns the
// assignments in; a grant on another assignment does not override it.
func TestAdminManager_CheckPermission_DenialWinsAcrossAssignments(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reverse bool
	}{
		{"grant visited first", false},
		{"denial visited first", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storage := &orderedAdminStorage{MemoryAdminStorage: NewMemoryAdminStorage(), reverse: tc.reverse}
			manager, err := NewAdminManager(AdminManagerOptions{
				AdminStorage:         storage,
				ImpersonationStorage: NewMemoryImpersonationStorage(),
				AuditLogger:          &mockAuditLogger{},
				TargetResolver:       allowAllTargetResolver{},
			})
			require.NoError(t, err)
			ctx := tenantctx.WithSystem(context.Background())
			const user uint64 = 41010

			_, err = manager.CreateAssignment(ctx, CreateAdminAssignmentOptions{
				UserID:      user,
				AdminRole:   AdminRoleUserAdmin,
				Permissions: []AdminPermission{PermAuditDelete},
				GrantedBy:   "system",
			})
			require.NoError(t, err)
			_, err = manager.CreateAssignment(ctx, CreateAdminAssignmentOptions{
				UserID:            user,
				AdminRole:         AdminRoleUserAdmin,
				DeniedPermissions: []AdminPermission{"audit:delete"},
				GrantedBy:         "system",
			})
			require.NoError(t, err)

			got, err := storage.GetUserAssignments(ctx, user)
			require.NoError(t, err)
			require.Len(t, got, 2)
			require.Equal(t, tc.reverse, len(got[0].DeniedPermissions) != 0, "storage order")

			resp, err := manager.CheckPermission(ctx, &AdminCheckRequest{UserID: user, Permission: PermAuditDelete})
			require.NoError(t, err)
			assert.False(t, resp.Allowed, "a denial on one applicable assignment must win over a grant on another")
		})
	}
}

// idOrderedAdminStorage returns a user's assignments sorted by ID, ascending
// or descending, so a test fixes which record storage yields first.
type idOrderedAdminStorage struct {
	*MemoryAdminStorage
	reverse bool
}

func (s *idOrderedAdminStorage) GetUserAssignments(ctx context.Context, userID uint64) ([]*AdminAssignment, error) {
	out, err := s.MemoryAdminStorage.GetUserAssignments(ctx, userID)
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if s.reverse {
			return out[i].ID > out[j].ID
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// TestAdminManager_CheckPermission_HiddenDenialKeepsVisibleExplanation: the
// decision is taken across every applicable record, and its explanation
// from the caller's visible ones alone (#3738). A tenant-local denial beside
// a shared one answers "explicitly denied" in either storage order, and a
// shared denial does not suppress the expiry note of a visible assignment.
func TestAdminManager_CheckPermission_HiddenDenialKeepsVisibleExplanation(t *testing.T) {
	const user = uint64(30123)
	past := time.Now().UTC().Add(-time.Hour)
	shared := &AdminAssignment{
		ID: "a-shared", UserID: user, AdminRole: AdminRoleTenantAdmin, Active: true,
		TenantIDs:         []string{"tenant-1", "tenant-2"},
		DeniedPermissions: []AdminPermission{PermUserImpersonate},
	}
	for _, tc := range []struct {
		name   string
		local  *AdminAssignment
		reason string
	}{
		{
			name: "visible denial",
			local: &AdminAssignment{
				ID: "b-local", UserID: user, AdminRole: AdminRoleTenantAdmin, Active: true,
				TenantIDs:         []string{"tenant-1"},
				DeniedPermissions: []AdminPermission{PermUserImpersonate},
			},
			reason: "permission user:impersonate is explicitly denied",
		},
		{
			name: "visible expiry",
			local: &AdminAssignment{
				ID: "b-local", UserID: user, AdminRole: AdminRoleTenantAdmin, Active: true,
				TenantIDs:   []string{"tenant-1"},
				Permissions: []AdminPermission{PermUserImpersonate},
				ExpiresAt:   &past,
			},
			reason: "permission user:impersonate not granted (some assignments expired)",
		},
	} {
		for _, reverse := range []bool{false, true} {
			t.Run(tc.name, func(t *testing.T) {
				storage := NewMemoryAdminStorage()
				sys := tenantctx.WithSystem(context.Background())
				sharedCopy, localCopy := *shared, *tc.local
				require.NoError(t, storage.CreateAssignment(sys, &sharedCopy))
				require.NoError(t, storage.CreateAssignment(sys, &localCopy))
				manager, err := NewAdminManager(AdminManagerOptions{
					AdminStorage:         &idOrderedAdminStorage{MemoryAdminStorage: storage, reverse: reverse},
					ImpersonationStorage: NewMemoryImpersonationStorage(),
				})
				require.NoError(t, err)

				resp, err := manager.CheckPermission(tenantctx.WithTenant(context.Background(), "tenant-1"),
					&AdminCheckRequest{UserID: user, Permission: PermUserImpersonate, TenantID: "tenant-1"})
				require.NoError(t, err)
				assert.False(t, resp.Allowed)
				assert.Equal(t, tc.reason, resp.Reason, "reverse=%v", reverse)
				assert.Empty(t, resp.AssignmentID)
			})
		}
	}
}
