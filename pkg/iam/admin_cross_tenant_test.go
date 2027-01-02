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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// adminCrossTenantFixture holds assignments the system tenant granted in
// tenant A, tenant B, both, and system scope (empty TenantIDs).
type adminCrossTenantFixture struct {
	manager                     *AdminManager
	inA, inB, inAB, systemScope *AdminAssignment
}

func newAdminCrossTenantFixture(t *testing.T) *adminCrossTenantFixture {
	t.Helper()
	sys := tenantctx.WithSystem(context.Background())
	manager, _ := createTestAdminManager(t)
	create := func(userID uint64, tenants []string) *AdminAssignment {
		a, err := manager.CreateAssignment(sys, CreateAdminAssignmentOptions{
			UserID:    userID,
			AdminRole: AdminRoleUserAdmin,
			TenantIDs: tenants,
			GrantedBy: "system-admin",
		})
		require.NoError(t, err)
		return a
	}
	return &adminCrossTenantFixture{
		manager:     manager,
		inA:         create(101, []string{"tenant-a"}),
		inB:         create(102, []string{"tenant-b"}),
		inAB:        create(103, []string{"tenant-a", "tenant-b"}),
		systemScope: create(104, nil),
	}
}

func isCrossTenant(err error) bool {
	var cross *tenantctx.CrossTenantError
	return errors.As(err, &cross)
}

// TestAdminManager_CrossTenantDenied proves a tenant caller reaches only the
// admin assignments wholly inside its own tenant (#2861, #2745).
func TestAdminManager_CrossTenantDenied(t *testing.T) {
	ctxA := tenantctx.WithTenant(context.Background(), "tenant-a")

	t.Run("get", func(t *testing.T) {
		f := newAdminCrossTenantFixture(t)
		got, err := f.manager.GetAssignment(ctxA, f.inA.ID)
		require.NoError(t, err)
		assert.Equal(t, f.inA.ID, got.ID)
		for _, foreign := range []*AdminAssignment{f.inB, f.inAB, f.systemScope} {
			_, err := f.manager.GetAssignment(ctxA, foreign.ID)
			assert.ErrorIs(t, err, ErrAdminAssignmentNotFound, "tenant A read %v", foreign.TenantIDs)
		}
	})

	t.Run("update a foreign assignment", func(t *testing.T) {
		f := newAdminCrossTenantFixture(t)
		active := false
		for _, foreign := range []*AdminAssignment{f.inB, f.inAB, f.systemScope} {
			_, err := f.manager.UpdateAssignment(ctxA, foreign.ID, UpdateAdminAssignmentOptions{Active: &active})
			assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)
			stored, err := f.manager.GetAssignment(tenantctx.WithSystem(context.Background()), foreign.ID)
			require.NoError(t, err)
			assert.True(t, stored.Active, "tenant A changed %v", foreign.TenantIDs)
		}
	})

	t.Run("update may not widen reach", func(t *testing.T) {
		f := newAdminCrossTenantFixture(t)
		for _, tenants := range [][]string{{"tenant-b"}, {"tenant-a", "tenant-b"}, {}} {
			_, err := f.manager.UpdateAssignment(ctxA, f.inA.ID, UpdateAdminAssignmentOptions{TenantIDs: tenants})
			assert.True(t, isCrossTenant(err), "tenant A set TenantIDs %v: %v", tenants, err)
		}
		stored, err := f.manager.GetAssignment(ctxA, f.inA.ID)
		require.NoError(t, err)
		assert.Equal(t, []string{"tenant-a"}, stored.TenantIDs)

		active := false
		updated, err := f.manager.UpdateAssignment(ctxA, f.inA.ID, UpdateAdminAssignmentOptions{Active: &active})
		require.NoError(t, err)
		assert.False(t, updated.Active)
	})

	t.Run("delete", func(t *testing.T) {
		f := newAdminCrossTenantFixture(t)
		for _, foreign := range []*AdminAssignment{f.inB, f.inAB, f.systemScope} {
			err := f.manager.DeleteAssignment(ctxA, foreign.ID)
			assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)
			_, err = f.manager.GetAssignment(tenantctx.WithSystem(context.Background()), foreign.ID)
			assert.NoError(t, err, "tenant A deleted %v", foreign.TenantIDs)
		}
		require.NoError(t, f.manager.DeleteAssignment(ctxA, f.inA.ID))
	})

	t.Run("create", func(t *testing.T) {
		f := newAdminCrossTenantFixture(t)
		for _, tenants := range [][]string{{"tenant-b"}, {"tenant-a", "tenant-b"}, nil} {
			_, err := f.manager.CreateAssignment(ctxA, CreateAdminAssignmentOptions{
				UserID: 200, AdminRole: AdminRoleUserAdmin, TenantIDs: tenants, GrantedBy: "admin-a",
			})
			assert.True(t, isCrossTenant(err), "tenant A granted TenantIDs %v: %v", tenants, err)
		}
		_, err := f.manager.CreateAssignment(ctxA, CreateAdminAssignmentOptions{
			UserID: 200, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-a"}, GrantedBy: "admin-a",
		})
		require.NoError(t, err)
	})

	t.Run("list", func(t *testing.T) {
		f := newAdminCrossTenantFixture(t)
		got, err := f.manager.ListAssignments(ctxA, ListAdminAssignmentsOptions{})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, f.inA.ID, got[0].ID)

		_, err = f.manager.ListAssignments(ctxA, ListAdminAssignmentsOptions{TenantID: "tenant-b"})
		assert.True(t, isCrossTenant(err), "tenant A listed tenant B: %v", err)

		all, err := f.manager.ListAssignments(tenantctx.WithSystem(context.Background()), ListAdminAssignmentsOptions{})
		require.NoError(t, err)
		assert.Len(t, all, 4, "the system tenant lists every assignment")
	})
}

// TestAdminManager_UnboundTenantRefused proves a context with no caller
// tenant is refused, never read as the system tenant (row multi-tenancy).
func TestAdminManager_UnboundTenantRefused(t *testing.T) {
	f := newAdminCrossTenantFixture(t)
	unbound := context.Background()
	isMissing := func(err error) bool {
		var missing *tenantctx.MissingTenantError
		return errors.As(err, &missing)
	}

	_, err := f.manager.GetAssignment(unbound, f.inA.ID)
	assert.True(t, isMissing(err), "get: %v", err)
	active := false
	_, err = f.manager.UpdateAssignment(unbound, f.inA.ID, UpdateAdminAssignmentOptions{Active: &active})
	assert.True(t, isMissing(err), "update: %v", err)
	assert.True(t, isMissing(f.manager.DeleteAssignment(unbound, f.inA.ID)), "delete")
	_, err = f.manager.ListAssignments(unbound, ListAdminAssignmentsOptions{})
	assert.True(t, isMissing(err), "list: %v", err)
	_, err = f.manager.CreateAssignment(unbound, CreateAdminAssignmentOptions{
		UserID: 300, AdminRole: AdminRoleUserAdmin, GrantedBy: "nobody",
	})
	assert.True(t, isMissing(err), "create: %v", err)
}
