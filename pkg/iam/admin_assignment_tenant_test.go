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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// requireCrossTenantForbidden asserts err is the forbidden cross-tenant
// refusal for an admin-assignment operation.
func requireCrossTenantForbidden(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	var qb *dberrors.QBError
	require.True(t, errors.As(err, &qb), "want *QBError, got %T", err)
	assert.Equal(t, dberrors.ErrForbidden, qb.Code)
	var cross *tenantctx.CrossTenantError
	require.True(t, errors.As(err, &cross), "want *CrossTenantError, got %v", err)
	assert.Equal(t, "tenant-a", cross.CallerTenant)
}

// TestAdminAssignment_TenantBound checks that a non-system caller reaches
// only assignments scoped wholly to its own tenant (#2861).
func TestAdminAssignment_TenantBound(t *testing.T) {
	manager, _ := createTestAdminManager(t)
	sysCtx := tenantctx.WithSystem(context.Background())

	create := func(tenantIDs []string) *AdminAssignment {
		a, err := manager.CreateAssignment(sysCtx, CreateAdminAssignmentOptions{
			UserID:    123,
			AdminRole: AdminRoleTenantAdmin,
			TenantIDs: tenantIDs,
			GrantedBy: "admin456",
		})
		require.NoError(t, err)
		return a
	}
	aRec := create([]string{"tenant-a"})
	bRec := create([]string{"tenant-b"})
	abRec := create([]string{"tenant-a", "tenant-b"})
	sysRec := create(nil)

	aCtx := tenantctx.WithTenant(context.Background(), "tenant-a")

	t.Run("get own tenant", func(t *testing.T) {
		got, err := manager.GetAssignment(aCtx, aRec.ID)
		require.NoError(t, err)
		assert.Equal(t, aRec.ID, got.ID)
	})

	t.Run("get outside tenant is not found", func(t *testing.T) {
		for _, rec := range []*AdminAssignment{bRec, abRec, sysRec} {
			got, err := manager.GetAssignment(aCtx, rec.ID)
			assert.ErrorIs(t, err, ErrAdminAssignmentNotFound, "assignment %v", rec.TenantIDs)
			assert.Nil(t, got)
		}
	})

	t.Run("update other tenant is not found and unchanged", func(t *testing.T) {
		active := false
		got, err := manager.UpdateAssignment(aCtx, bRec.ID, UpdateAdminAssignmentOptions{
			TenantIDs: []string{"tenant-a"},
			Active:    &active,
		})
		assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)
		assert.Nil(t, got)

		stored, err := manager.GetAssignment(sysCtx, bRec.ID)
		require.NoError(t, err)
		assert.Equal(t, []string{"tenant-b"}, stored.TenantIDs)
		assert.True(t, stored.Active)
	})

	t.Run("delete other tenant is not found and still present", func(t *testing.T) {
		err := manager.DeleteAssignment(aCtx, bRec.ID)
		assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)

		_, err = manager.GetAssignment(sysCtx, bRec.ID)
		require.NoError(t, err)
	})

	t.Run("update rescoping outside tenant is forbidden", func(t *testing.T) {
		for _, ids := range [][]string{{"tenant-b"}, {}} {
			got, err := manager.UpdateAssignment(aCtx, aRec.ID, UpdateAdminAssignmentOptions{TenantIDs: ids})
			requireCrossTenantForbidden(t, err)
			assert.Nil(t, got)

			stored, err := manager.GetAssignment(sysCtx, aRec.ID)
			require.NoError(t, err)
			assert.Equal(t, []string{"tenant-a"}, stored.TenantIDs)
		}
	})

	t.Run("create outside tenant is forbidden", func(t *testing.T) {
		for _, ids := range [][]string{{"tenant-b"}, nil} {
			got, err := manager.CreateAssignment(aCtx, CreateAdminAssignmentOptions{
				UserID:    456,
				AdminRole: AdminRoleTenantAdmin,
				TenantIDs: ids,
				GrantedBy: "admin456",
			})
			requireCrossTenantForbidden(t, err)
			assert.Nil(t, got)
		}
	})

	t.Run("list for caller", func(t *testing.T) {
		got, err := manager.ListAssignmentsForCaller(aCtx, ListAdminAssignmentsOptions{})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, aRec.ID, got[0].ID)

		got, err = manager.ListAssignmentsForCaller(aCtx, ListAdminAssignmentsOptions{TenantID: "tenant-b"})
		requireCrossTenantForbidden(t, err)
		assert.Nil(t, got)
	})

	t.Run("unbound tenant fails closed", func(t *testing.T) {
		got, err := manager.GetAssignment(context.Background(), aRec.ID)
		assert.Error(t, err)
		assert.Nil(t, got)
	})

	t.Run("system caller sees all", func(t *testing.T) {
		for _, rec := range []*AdminAssignment{aRec, bRec, abRec, sysRec} {
			_, err := manager.GetAssignment(sysCtx, rec.ID)
			assert.NoError(t, err)
		}
		got, err := manager.ListAssignmentsForCaller(sysCtx, ListAdminAssignmentsOptions{})
		require.NoError(t, err)
		assert.Len(t, got, 4)
	})
}

// TestAdminAssignment_ListForCallerPagesAfterFilter proves a tenant admin's
// Limit and Offset page the tenant-filtered list: assignments that also name
// another tenant never shorten or empty a page while more rows exist.
func TestAdminAssignment_ListForCallerPagesAfterFilter(t *testing.T) {
	manager, _ := createTestAdminManager(t)
	sysCtx := tenantctx.WithSystem(context.Background())

	create := func(userID uint64, tenantIDs []string) {
		_, err := manager.CreateAssignment(sysCtx, CreateAdminAssignmentOptions{
			UserID:    userID,
			AdminRole: AdminRoleTenantAdmin,
			TenantIDs: tenantIDs,
			GrantedBy: "admin456",
		})
		require.NoError(t, err)
	}
	for _, id := range []uint64{201, 202, 203} {
		create(id, []string{"tenant-a"})
	}
	for _, id := range []uint64{204, 205} {
		create(id, []string{"tenant-a", "tenant-b"})
	}

	aCtx := tenantctx.WithTenant(context.Background(), "tenant-a")
	want := map[uint64]bool{201: true, 202: true, 203: true}

	for _, tc := range []struct {
		name string
		opts ListAdminAssignmentsOptions
		n    int
	}{
		{"first page", ListAdminAssignmentsOptions{Limit: 2}, 2},
		{"second page", ListAdminAssignmentsOptions{Limit: 2, Offset: 2}, 1},
		{"offset past end", ListAdminAssignmentsOptions{Offset: 3}, 0},
		{"no paging", ListAdminAssignmentsOptions{}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := manager.ListAssignmentsForCaller(aCtx, tc.opts)
			require.NoError(t, err)
			require.Len(t, got, tc.n)
			for _, a := range got {
				assert.True(t, want[a.UserID], "user %d is outside tenant-a's own assignments", a.UserID)
			}
		})
	}
}
