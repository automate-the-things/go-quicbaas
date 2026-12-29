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

package iam

import (
	"context"
	"strings"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// otherTenantResolver finds every user, always as a user of tenant.
type otherTenantResolver struct {
	tenant  string
	nilUser bool
}

func (r *otherTenantResolver) GetUser(_ context.Context, _ string, userID uint64) (*User, error) {
	if r.nilUser {
		return nil, nil
	}
	return &User{ID: userID, TenantID: r.tenant}, nil
}

// A tenant caller grants only to a user the resolver places in the caller's
// tenant: a lookup that succeeds with a user of another tenant, or with no
// user at all, is refused on create and on update.
func TestAssignmentForCaller_ResolvedUserMustBeOfCallerTenant(t *testing.T) {
	for name, resolver := range map[string]*otherTenantResolver{
		"other tenant": {tenant: "tenant-2"},
		"no user":      {nilUser: true},
	} {
		t.Run(name, func(t *testing.T) {
			m, err := NewAdminManager(AdminManagerOptions{
				AdminStorage:         NewMemoryAdminStorage(),
				ImpersonationStorage: NewMemoryImpersonationStorage(),
				AuditLogger:          NewNodeAuditLogger(qrdbsdk.NewAuditRingBuffer(1000)),
				TargetResolver:       resolver,
			})
			require.NoError(t, err)
			ctx := tenantCtx("tenant-1")

			_, err = m.CreateAssignmentForCaller(ctx, CreateAdminAssignmentOptions{
				UserID: 60001, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1"}, GrantedBy: "admin",
			})
			require.Error(t, err)
			assert.Equal(t, dberrors.ErrNotFound, dberrors.Code(err), "want ErrNotFound, got %v", err)

			a := seedAssignment(t, m, 60001, []string{"tenant-1"})
			_, err = m.UpdateAssignmentForCaller(ctx, a.ID, UpdateAdminAssignmentOptions{
				Permissions: []AdminPermission{PermUserRead},
			})
			require.Error(t, err)
			assert.Equal(t, dberrors.ErrNotFound, dberrors.Code(err), "want ErrNotFound, got %v", err)
		})
	}
}

// A tenant caller's denied check answers from the caller's tenant's
// assignments alone: an expired assignment of another tenant, or of a set
// shared with another tenant, is not mentioned, and neither is a denial
// carried by an assignment shared with another tenant.
func TestCheckPermission_DeniedAnswerOmitsForeignAssignments(t *testing.T) {
	m := newTenantScopeTestManager(t)
	sys := tenantctx.WithSystem(context.Background())
	past := time.Now().UTC().Add(-time.Hour)

	for _, a := range []*AdminAssignment{
		{ID: "foreign-expired", UserID: 70001, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-2"}, ExpiresAt: &past, Active: true, GrantedBy: "sys"},
		{ID: "shared-expired", UserID: 70001, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1", "tenant-2"}, ExpiresAt: &past, Active: true, GrantedBy: "sys"},
	} {
		require.NoError(t, m.adminStorage.CreateAssignment(sys, a))
	}
	resp, err := m.CheckPermission(tenantCtx("tenant-1"), &AdminCheckRequest{UserID: 70001, Permission: PermUserRead, TenantID: "tenant-1"})
	require.NoError(t, err)
	assert.False(t, resp.Allowed)
	assert.False(t, strings.Contains(resp.Reason, "expired"), "reason %q reveals another tenant's assignment", resp.Reason)
	assert.Empty(t, resp.AssignmentID)
	resp, err = m.CheckPermission(sys, &AdminCheckRequest{UserID: 70001, Permission: PermUserRead, TenantID: "tenant-1"})
	require.NoError(t, err)
	assert.False(t, resp.Allowed)
	assert.Contains(t, resp.Reason, "expired", "the system sees the shared assignment that applies")

	// An active shared assignment that denies the permission still denies,
	// but a tenant caller is not told an assignment denied it.
	require.NoError(t, m.adminStorage.CreateAssignment(sys, &AdminAssignment{
		ID: "shared-deny", UserID: 70002, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1", "tenant-2"},
		DeniedPermissions: []AdminPermission{PermUserRead}, Active: true, GrantedBy: "sys",
	}))
	resp, err = m.CheckPermission(tenantCtx("tenant-1"), &AdminCheckRequest{UserID: 70002, Permission: PermUserRead, TenantID: "tenant-1"})
	require.NoError(t, err)
	assert.False(t, resp.Allowed)
	assert.NotContains(t, resp.Reason, "denied")
	resp, err = m.CheckPermission(sys, &AdminCheckRequest{UserID: 70002, Permission: PermUserRead, TenantID: "tenant-1"})
	require.NoError(t, err)
	assert.False(t, resp.Allowed)
	assert.Contains(t, resp.Reason, "denied")
}
