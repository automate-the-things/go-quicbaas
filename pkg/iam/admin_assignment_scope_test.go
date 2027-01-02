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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// seedAssignment stores an assignment through the unscoped call, the way
// boot does.
func seedAssignment(t *testing.T, m *AdminManager, userID uint64, tenantIDs []string) *AdminAssignment {
	t.Helper()
	a, err := m.CreateAssignment(tenantctx.WithSystem(context.Background()), CreateAdminAssignmentOptions{
		UserID:    userID,
		AdminRole: AdminRoleUserAdmin,
		TenantIDs: tenantIDs,
		GrantedBy: "seed",
	})
	require.NoError(t, err)
	return a
}

func requireForbidden(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, dberrors.ErrForbidden, dberrors.Code(err), "want ErrForbidden, got %v", err)
}

func tenantCtx(tenant string) context.Context {
	return tenantctx.WithTenant(context.Background(), tenant)
}

// (a) A tenant-2 caller cannot read, change or delete a tenant-1 assignment.
func TestAssignmentForCaller_OtherTenantIsNotFound(t *testing.T) {
	m := newTenantScopeTestManager(t)
	a := seedAssignment(t, m, 50001, []string{"tenant-1"})
	ctx := tenantCtx("tenant-2")

	_, err := m.GetAssignmentForCaller(ctx, a.ID)
	assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)

	role := AdminRoleAuditAdmin
	_, err = m.UpdateAssignmentForCaller(ctx, a.ID, UpdateAdminAssignmentOptions{AdminRole: &role})
	assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)

	err = m.DeleteAssignmentForCaller(ctx, a.ID)
	assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)

	after, err := m.GetAssignment(tenantctx.WithSystem(context.Background()), a.ID)
	require.NoError(t, err)
	assert.Equal(t, AdminRoleUserAdmin, after.AdminRole)
	assert.Equal(t, []string{"tenant-1"}, after.TenantIDs)
}

// (b) A tenant-1 caller can read, change and delete its own assignment.
func TestAssignmentForCaller_SameTenantSucceeds(t *testing.T) {
	m := newTenantScopeTestManager(t)
	a := seedAssignment(t, m, 50001, []string{"tenant-1"})
	ctx := tenantCtx("tenant-1")

	got, err := m.GetAssignmentForCaller(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, a.ID, got.ID)

	role := AdminRoleAuditAdmin
	updated, err := m.UpdateAssignmentForCaller(ctx, a.ID, UpdateAdminAssignmentOptions{AdminRole: &role})
	require.NoError(t, err)
	assert.Equal(t, AdminRoleAuditAdmin, updated.AdminRole)

	require.NoError(t, m.DeleteAssignmentForCaller(ctx, a.ID))
	_, err = m.GetAssignment(tenantctx.WithSystem(context.Background()), a.ID)
	assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)
}

// (c) A multi-tenant assignment is outside the reach of each named tenant:
// only a caller whose tenant it wholly belongs to reads or changes it.
func TestAssignmentForCaller_MultiTenantIsNotFound(t *testing.T) {
	m := newTenantScopeTestManager(t)
	a := seedAssignment(t, m, 50001, []string{"tenant-1", "tenant-2"})
	ctx := tenantCtx("tenant-1")

	_, err := m.GetAssignmentForCaller(ctx, a.ID)
	assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)

	role := AdminRoleAuditAdmin
	_, err = m.UpdateAssignmentForCaller(ctx, a.ID, UpdateAdminAssignmentOptions{AdminRole: &role})
	assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)

	err = m.DeleteAssignmentForCaller(ctx, a.ID)
	assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)

	after, err := m.GetAssignment(tenantctx.WithSystem(context.Background()), a.ID)
	require.NoError(t, err)
	assert.Equal(t, AdminRoleUserAdmin, after.AdminRole)
}

// (d) A tenant caller can only create or retarget assignments wholly in
// its own tenant.
func TestAssignmentForCaller_CreateAndRetargetTenantIDs(t *testing.T) {
	m := newTenantScopeTestManager(t)
	ctx := tenantCtx("tenant-1")

	for name, ids := range map[string][]string{
		"other":  {"tenant-2"},
		"mixed":  {"tenant-1", "tenant-2"},
		"empty":  nil,
		"system": {tenantctx.SystemTenantID},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := m.CreateAssignmentForCaller(ctx, CreateAdminAssignmentOptions{
				UserID: 50001, AdminRole: AdminRoleUserAdmin, TenantIDs: ids, GrantedBy: "t1",
			})
			requireForbidden(t, err)
		})
	}

	created, err := m.CreateAssignmentForCaller(ctx, CreateAdminAssignmentOptions{
		UserID: 50001, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1"}, GrantedBy: "t1",
	})
	require.NoError(t, err)

	_, err = m.UpdateAssignmentForCaller(ctx, created.ID, UpdateAdminAssignmentOptions{TenantIDs: []string{"tenant-2"}})
	requireForbidden(t, err)

	after, err := m.GetAssignment(tenantctx.WithSystem(context.Background()), created.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant-1"}, after.TenantIDs)
}

// An empty tenant ID ahead of a foreign one must not end the check: the
// payload ["", "other-tenant"] is refused on create and on retarget, and
// nothing is stored or changed.
func TestAssignmentForCaller_EmptyThenForeignTenantIDRefused(t *testing.T) {
	m := newTenantScopeTestManager(t)
	ctx := tenantCtx("tenant-1")
	ids := []string{"", "other-tenant"}

	_, err := m.CreateAssignmentForCaller(ctx, CreateAdminAssignmentOptions{
		UserID: 50002, AdminRole: AdminRoleUserAdmin, TenantIDs: ids, GrantedBy: "t1",
	})
	requireForbidden(t, err)
	stored, err := m.ListAssignments(tenantctx.WithSystem(context.Background()), ListAdminAssignmentsOptions{UserID: 50002})
	require.NoError(t, err)
	assert.Empty(t, stored, "a refused create must store nothing")

	created, err := m.CreateAssignmentForCaller(ctx, CreateAdminAssignmentOptions{
		UserID: 50001, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1"}, GrantedBy: "t1",
	})
	require.NoError(t, err)

	_, err = m.UpdateAssignmentForCaller(ctx, created.ID, UpdateAdminAssignmentOptions{TenantIDs: ids})
	requireForbidden(t, err)

	after, err := m.GetAssignment(tenantctx.WithSystem(context.Background()), created.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant-1"}, after.TenantIDs)
}

// An empty tenant list is the scope of the system tenant, so an update that
// carries one is refused for a system caller too, and changes nothing.
func TestUpdateAssignment_EmptyTenantIDsRefused(t *testing.T) {
	type updateFunc func(*AdminManager, context.Context, string, UpdateAdminAssignmentOptions) (*AdminAssignment, error)
	sysCtx := tenantctx.WithSystem(context.Background())
	role := AdminRoleAuditAdmin
	inactive := false

	for name, update := range map[string]updateFunc{
		"UpdateAssignment":          (*AdminManager).UpdateAssignment,
		"UpdateAssignmentForCaller": (*AdminManager).UpdateAssignmentForCaller,
	} {
		t.Run(name, func(t *testing.T) {
			m := newTenantScopeTestManager(t)
			a := seedAssignment(t, m, 50001, []string{"tenant-1", "tenant-2"})
			stored, err := m.GetAssignment(sysCtx, a.ID)
			require.NoError(t, err)
			before := *stored

			_, err = update(m, sysCtx, a.ID, UpdateAdminAssignmentOptions{
				AdminRole: &role,
				TenantIDs: []string{},
				Active:    &inactive,
				Metadata:  map[string]string{"k": "v"},
			})
			require.Error(t, err)
			assert.True(t, dberrors.IsInvalidInput(err), "want an invalid-input error, got %v", err)
			assert.ErrorContains(t, err, "tenant_ids")

			after, err := m.GetAssignment(sysCtx, a.ID)
			require.NoError(t, err)
			assert.Equal(t, before, *after)

			updated, err := update(m, sysCtx, a.ID, UpdateAdminAssignmentOptions{TenantIDs: []string{"tenant-2"}})
			require.NoError(t, err)
			assert.Equal(t, []string{"tenant-2"}, updated.TenantIDs)
		})
	}
}

// An assignment made without tenants keeps its scope while its other fields
// are updated.
func TestUpdateAssignment_SystemScopeOtherFields(t *testing.T) {
	m := newTenantScopeTestManager(t)
	a := seedAssignment(t, m, 50002, nil)
	sysCtx := tenantctx.WithSystem(context.Background())
	role := AdminRoleAuditAdmin

	_, err := m.UpdateAssignment(sysCtx, a.ID, UpdateAdminAssignmentOptions{
		AdminRole:         &role,
		DeniedPermissions: []AdminPermission{PermUserDelete},
	})
	require.NoError(t, err)

	after, err := m.GetAssignment(sysCtx, a.ID)
	require.NoError(t, err)
	assert.Empty(t, after.TenantIDs)
	assert.Equal(t, AdminRoleAuditAdmin, after.AdminRole)
	assert.Equal(t, []AdminPermission{PermUserDelete}, after.DeniedPermissions)
}

// (e) A tenant caller's list is narrowed to assignments wholly in its
// tenant, and naming another tenant is refused.
func TestAssignmentForCaller_ListNarrowsToCallerTenant(t *testing.T) {
	m := newTenantScopeTestManager(t)
	own := seedAssignment(t, m, 50001, []string{"tenant-1"})
	seedAssignment(t, m, 50001, []string{"tenant-1", "tenant-2"})
	seedAssignment(t, m, 50001, []string{"tenant-2"})
	seedAssignment(t, m, 50002, nil)
	ctx := tenantCtx("tenant-1")

	list, err := m.ListAssignmentsForCaller(ctx, ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	ids := make([]string, 0, len(list))
	for _, a := range list {
		ids = append(ids, a.ID)
	}
	assert.ElementsMatch(t, []string{own.ID}, ids)

	_, err = m.ListAssignmentsForCaller(ctx, ListAdminAssignmentsOptions{TenantID: "tenant-2"})
	requireForbidden(t, err)
}

// (f) A system caller keeps the unscoped behaviour.
func TestAssignmentForCaller_SystemCallerUnchanged(t *testing.T) {
	m := newTenantScopeTestManager(t)
	a := seedAssignment(t, m, 50001, []string{"tenant-1"})
	ctx := tenantctx.WithSystem(context.Background())

	_, err := m.GetAssignmentForCaller(ctx, a.ID)
	require.NoError(t, err)

	role := AdminRoleAuditAdmin
	_, err = m.UpdateAssignmentForCaller(ctx, a.ID, UpdateAdminAssignmentOptions{AdminRole: &role})
	require.NoError(t, err)

	created, err := m.CreateAssignmentForCaller(ctx, CreateAdminAssignmentOptions{
		UserID: 50001, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-2"}, GrantedBy: "sys",
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant-2"}, created.TenantIDs)

	list, err := m.ListAssignmentsForCaller(ctx, ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	assert.Len(t, list, 2)

	require.NoError(t, m.DeleteAssignmentForCaller(ctx, a.ID))
}

// (g) A context with no tenant bound is refused by every scoped call.
func TestAssignmentForCaller_NoTenantRefused(t *testing.T) {
	m := newTenantScopeTestManager(t)
	a := seedAssignment(t, m, 50001, []string{"tenant-1"})
	ctx := context.Background()

	_, err := m.CreateAssignmentForCaller(ctx, CreateAdminAssignmentOptions{
		UserID: 50001, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1"}, GrantedBy: "x",
	})
	requireForbidden(t, err)
	_, err = m.GetAssignmentForCaller(ctx, a.ID)
	requireForbidden(t, err)
	role := AdminRoleAuditAdmin
	_, err = m.UpdateAssignmentForCaller(ctx, a.ID, UpdateAdminAssignmentOptions{AdminRole: &role})
	requireForbidden(t, err)
	requireForbidden(t, m.DeleteAssignmentForCaller(ctx, a.ID))
	_, err = m.ListAssignmentsForCaller(ctx, ListAdminAssignmentsOptions{})
	requireForbidden(t, err)

	_, err = m.GetAssignment(tenantctx.WithSystem(context.Background()), a.ID)
	require.NoError(t, err)
}

// (h) Only the system grants super_admin: a tenant caller naming it is
// refused on create and on update, even confined to its own tenant, and
// nothing is stored or changed. The system still grants it.
func TestAssignmentForCaller_SuperAdminOnlyBySystem(t *testing.T) {
	m := newTenantScopeTestManager(t)
	ctx := tenantCtx("tenant-1")

	_, err := m.CreateAssignmentForCaller(ctx, CreateAdminAssignmentOptions{
		UserID: 50004, AdminRole: AdminRoleSuperAdmin, TenantIDs: []string{"tenant-1"}, GrantedBy: "t1",
	})
	requireForbidden(t, err)
	stored, err := m.ListAssignments(tenantctx.WithSystem(context.Background()), ListAdminAssignmentsOptions{UserID: 50004})
	require.NoError(t, err)
	assert.Empty(t, stored, "a refused create must store nothing")

	own := seedAssignment(t, m, 50005, []string{"tenant-1"})
	role := AdminRoleSuperAdmin
	_, err = m.UpdateAssignmentForCaller(ctx, own.ID, UpdateAdminAssignmentOptions{AdminRole: &role})
	requireForbidden(t, err)
	after, err := m.GetAssignment(tenantctx.WithSystem(context.Background()), own.ID)
	require.NoError(t, err)
	assert.Equal(t, AdminRoleUserAdmin, after.AdminRole)

	sys := tenantctx.WithSystem(context.Background())
	created, err := m.CreateAssignmentForCaller(sys, CreateAdminAssignmentOptions{
		UserID: 50004, AdminRole: AdminRoleSuperAdmin, TenantIDs: []string{"tenant-1"}, GrantedBy: "sys",
	})
	require.NoError(t, err)
	assert.Equal(t, AdminRoleSuperAdmin, created.AdminRole)
	updated, err := m.UpdateAssignmentForCaller(sys, own.ID, UpdateAdminAssignmentOptions{AdminRole: &role})
	require.NoError(t, err)
	assert.Equal(t, AdminRoleSuperAdmin, updated.AdminRole)
}

// AuthorizeAdminAssignmentRole refuses an unbound caller tenant, refuses
// super_admin from a tenant caller and lets every other role through.
func TestAuthorizeAdminAssignmentRole(t *testing.T) {
	requireForbidden(t, AuthorizeAdminAssignmentRole(context.Background(), "op", AdminRoleUserAdmin))
	requireForbidden(t, AuthorizeAdminAssignmentRole(tenantCtx("tenant-1"), "op", AdminRoleSuperAdmin))
	assert.NoError(t, AuthorizeAdminAssignmentRole(tenantCtx("tenant-1"), "op", AdminRoleTenantAdmin))
	assert.NoError(t, AuthorizeAdminAssignmentRole(tenantctx.WithSystem(context.Background()), "op", AdminRoleSuperAdmin))
}

// AuthorizeAdminAssignmentPermissions refuses an unbound caller tenant and,
// from a tenant caller, every permission only super_admin carries and any
// unknown one; it lets a tenant caller name a permission a grantable role
// carries, and lets the system name any.
func TestAuthorizeAdminAssignmentPermissions(t *testing.T) {
	requireForbidden(t, AuthorizeAdminAssignmentPermissions(context.Background(), "op", []AdminPermission{PermUserRead}))
	for _, perm := range []AdminPermission{PermTenantCreate, PermTenantDelete, PermUserImpersonate, PermAuditDelete, "made:up"} {
		requireForbidden(t, AuthorizeAdminAssignmentPermissions(tenantCtx("tenant-1"), "op", []AdminPermission{PermUserRead, perm}))
		assert.NoError(t, AuthorizeAdminAssignmentPermissions(tenantctx.WithSystem(context.Background()), "op", []AdminPermission{perm}))
	}
	assert.NoError(t, AuthorizeAdminAssignmentPermissions(tenantCtx("tenant-1"), "op", nil))
	assert.NoError(t, AuthorizeAdminAssignmentPermissions(tenantCtx("tenant-1"), "op",
		[]AdminPermission{PermTenantUpdate, PermAuditExport, PermAgentAdmin}))
}

// A tenant caller can neither create nor update an own-tenant assignment
// whose explicit permissions carry a super_admin-only permission: the refusal
// stores nothing, and CheckPermission does not grant it. The system can.
func TestAssignmentForCaller_SuperAdminPermissionsAreSystemOnly(t *testing.T) {
	m := newTenantScopeTestManager(t)
	ctx := tenantCtx("tenant-1")
	sys := tenantctx.WithSystem(context.Background())
	reserved := []AdminPermission{PermTenantCreate}

	_, err := m.CreateAssignmentForCaller(ctx, CreateAdminAssignmentOptions{
		UserID: 50001, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1"},
		Permissions: reserved, GrantedBy: "t1",
	})
	requireForbidden(t, err)
	stored, err := m.ListAssignments(sys, ListAdminAssignmentsOptions{UserID: 50001})
	require.NoError(t, err)
	assert.Empty(t, stored, "a refused create must store nothing")

	a := seedAssignment(t, m, 50001, []string{"tenant-1"})
	_, err = m.UpdateAssignmentForCaller(ctx, a.ID, UpdateAdminAssignmentOptions{Permissions: reserved})
	requireForbidden(t, err)
	after, err := m.GetAssignment(sys, a.ID)
	require.NoError(t, err)
	assert.Empty(t, after.Permissions, "a refused update must change nothing")

	check, err := m.CheckPermission(sys, &AdminCheckRequest{UserID: 50001, Permission: PermTenantCreate, TenantID: "tenant-1"})
	require.NoError(t, err)
	assert.False(t, check.Allowed, "the refused permission must not be granted")

	_, err = m.UpdateAssignmentForCaller(sys, a.ID, UpdateAdminAssignmentOptions{Permissions: reserved})
	require.NoError(t, err)
	_, err = m.CreateAssignmentForCaller(sys, CreateAdminAssignmentOptions{
		UserID: 50002, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1"},
		Permissions: reserved, GrantedBy: "sys",
	})
	require.NoError(t, err)
}

// FilterAdminAssignments keeps exactly what ListAssignmentsForCaller keeps,
// so a listing that method already filtered passes through it unchanged:
// a transport filtering again cannot shorten a page.
func TestFilterAdminAssignments_AgreesWithListAssignmentsForCaller(t *testing.T) {
	m := newTenantScopeTestManager(t)
	own := seedAssignment(t, m, 50001, []string{"tenant-1"})
	seedAssignment(t, m, 50002, []string{"tenant-1", "tenant-2"})
	seedAssignment(t, m, 50003, []string{"tenant-2"})
	seedAssignment(t, m, 50004, nil)
	ctx := tenantCtx("tenant-1")
	sys := tenantctx.WithSystem(context.Background())

	listed, err := m.ListAssignmentsForCaller(ctx, ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, own.ID, listed[0].ID)

	again, err := FilterAdminAssignments(ctx, "op", listed)
	require.NoError(t, err)
	assert.Equal(t, listed, again)

	all, err := m.ListAssignments(sys, ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	require.Len(t, all, 4)
	filtered, err := FilterAdminAssignments(ctx, "op", all)
	require.NoError(t, err)
	assert.Equal(t, listed, filtered)
}

// (i) A tenant caller grants only to a user of its own tenant: a user the
// identity store does not hold in the caller's tenant answers not-found,
// and a manager with no resolver refuses the grant. Nothing is stored. The
// system grants to any user.
func TestAssignmentForCaller_UserOfCallerTenantOnly(t *testing.T) {
	m := newTenantScopeTestManager(t)
	ctx := tenantCtx("tenant-1")
	sys := tenantctx.WithSystem(context.Background())

	// 50002 is a user of the system tenant, not of tenant-1.
	_, err := m.CreateAssignmentForCaller(ctx, CreateAdminAssignmentOptions{
		UserID: 50002, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1"}, GrantedBy: "t1",
	})
	require.Error(t, err)
	assert.Equal(t, dberrors.ErrNotFound, dberrors.Code(err), "want ErrNotFound, got %v", err)
	stored, err := m.ListAssignments(sys, ListAdminAssignmentsOptions{UserID: 50002})
	require.NoError(t, err)
	assert.Empty(t, stored, "a refused create must store nothing")

	created, err := m.CreateAssignmentForCaller(ctx, CreateAdminAssignmentOptions{
		UserID: 50001, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1"}, GrantedBy: "t1",
	})
	require.NoError(t, err)
	assert.Equal(t, uint64(50001), created.UserID)

	_, err = m.CreateAssignmentForCaller(sys, CreateAdminAssignmentOptions{
		UserID: 50002, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1"}, GrantedBy: "sys",
	})
	require.NoError(t, err)

	unresolved, err := NewAdminManager(AdminManagerOptions{
		AdminStorage:         NewMemoryAdminStorage(),
		ImpersonationStorage: NewMemoryImpersonationStorage(),
	})
	require.NoError(t, err)
	_, err = unresolved.CreateAssignmentForCaller(ctx, CreateAdminAssignmentOptions{
		UserID: 50001, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1"}, GrantedBy: "t1",
	})
	require.Error(t, err)
	stored, err = unresolved.ListAssignments(sys, ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	assert.Empty(t, stored, "a grant with no resolver must store nothing")
}

func TestUpdateAssignmentForCaller_PartialUpdateKeepsReservedGrantRefused(t *testing.T) {
	m := newTenantScopeTestManager(t)
	ctx := tenantCtx("tenant-1")
	sys := tenantctx.WithSystem(context.Background())
	inactive := false
	active := true

	// The system grants a permission only super_admin may grant, then
	// deactivates the assignment. A tenant caller's update that names no
	// permission must not bring it back into force.
	reserved, err := m.CreateAssignmentForCaller(sys, CreateAdminAssignmentOptions{
		UserID: 50001, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1"},
		Permissions: []AdminPermission{PermTenantCreate}, GrantedBy: "sys",
	})
	require.NoError(t, err)
	_, err = m.UpdateAssignmentForCaller(sys, reserved.ID, UpdateAdminAssignmentOptions{Active: &inactive})
	require.NoError(t, err)
	_, err = m.UpdateAssignmentForCaller(ctx, reserved.ID, UpdateAdminAssignmentOptions{Active: &active})
	requireForbidden(t, err)
	after, err := m.GetAssignment(sys, reserved.ID)
	require.NoError(t, err)
	assert.False(t, after.Active, "a refused update must change nothing")

	// The same holds for a stored super_admin role.
	super, err := m.CreateAssignmentForCaller(sys, CreateAdminAssignmentOptions{
		UserID: 50001, AdminRole: AdminRoleSuperAdmin, TenantIDs: []string{"tenant-1"}, GrantedBy: "sys",
	})
	require.NoError(t, err)
	_, err = m.UpdateAssignmentForCaller(ctx, super.ID, UpdateAdminAssignmentOptions{Metadata: map[string]string{"k": "v"}})
	requireForbidden(t, err)
	after, err = m.GetAssignment(sys, super.ID)
	require.NoError(t, err)
	assert.Empty(t, after.Metadata, "a refused update must change nothing")

	// Replacing the reserved grants with grantable ones is allowed.
	userAdmin := AdminRoleUserAdmin
	_, err = m.UpdateAssignmentForCaller(ctx, super.ID, UpdateAdminAssignmentOptions{AdminRole: &userAdmin})
	require.NoError(t, err)
	_, err = m.UpdateAssignmentForCaller(ctx, reserved.ID, UpdateAdminAssignmentOptions{
		Permissions: []AdminPermission{}, Active: &active,
	})
	require.NoError(t, err)
}

func TestUpdateAssignmentForCaller_RefusesForeignUser(t *testing.T) {
	m := newTenantScopeTestManager(t)
	ctx := tenantCtx("tenant-1")
	sys := tenantctx.WithSystem(context.Background())

	// 50002 is a user of the system tenant, not of tenant-1, though the
	// system placed an assignment for it in tenant-1.
	a := seedAssignment(t, m, 50002, []string{"tenant-1"})
	_, err := m.UpdateAssignmentForCaller(ctx, a.ID, UpdateAdminAssignmentOptions{
		Permissions: []AdminPermission{PermUserRead},
	})
	require.Error(t, err)
	assert.Equal(t, dberrors.ErrNotFound, dberrors.Code(err), "want ErrNotFound, got %v", err)
	after, err := m.GetAssignment(sys, a.ID)
	require.NoError(t, err)
	assert.Empty(t, after.Permissions, "a refused update must change nothing")

	own := seedAssignment(t, m, 50001, []string{"tenant-1"})
	_, err = m.UpdateAssignmentForCaller(ctx, own.ID, UpdateAdminAssignmentOptions{
		Permissions: []AdminPermission{PermUserRead},
	})
	require.NoError(t, err)
}
