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
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// tenantStoresAdminStorage keeps one MemoryAdminStorage per tenant and
// routes each call by the tenant bound to ctx (none, or the system tenant,
// is the system store), the way a tenant-routed KV store does. It records
// the tenant of every read.
type tenantStoresAdminStorage struct {
	mu     sync.Mutex
	stores map[string]*MemoryAdminStorage
	reads  []string
}

func newTenantStoresAdminStorage() *tenantStoresAdminStorage {
	return &tenantStoresAdminStorage{stores: map[string]*MemoryAdminStorage{}}
}

func (s *tenantStoresAdminStorage) tenantOf(ctx context.Context) string {
	tenant, err := tenantctx.FromContext(ctx, "test")
	if err != nil || tenantctx.IsSystem(tenant) {
		return tenantctx.SystemTenantID
	}
	return tenant
}

func (s *tenantStoresAdminStorage) of(ctx context.Context) *MemoryAdminStorage {
	s.mu.Lock()
	defer s.mu.Unlock()
	tenant := s.tenantOf(ctx)
	store, ok := s.stores[tenant]
	if !ok {
		store = NewMemoryAdminStorage()
		s.stores[tenant] = store
	}
	return store
}

func (s *tenantStoresAdminStorage) read(ctx context.Context) *MemoryAdminStorage {
	s.mu.Lock()
	s.reads = append(s.reads, s.tenantOf(ctx))
	s.mu.Unlock()
	return s.of(ctx)
}

func (s *tenantStoresAdminStorage) readTenants() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reads...)
}

func (s *tenantStoresAdminStorage) CreateAssignment(ctx context.Context, a *AdminAssignment) error {
	return s.of(ctx).CreateAssignment(ctx, a)
}

func (s *tenantStoresAdminStorage) GetAssignment(ctx context.Context, id string) (*AdminAssignment, error) {
	return s.read(ctx).GetAssignment(ctx, id)
}

func (s *tenantStoresAdminStorage) UpdateAssignment(ctx context.Context, a *AdminAssignment) error {
	return s.of(ctx).UpdateAssignment(ctx, a)
}

func (s *tenantStoresAdminStorage) DeleteAssignment(ctx context.Context, id string) error {
	return s.of(ctx).DeleteAssignment(ctx, id)
}

func (s *tenantStoresAdminStorage) ListAssignments(ctx context.Context, opts ListAdminAssignmentsOptions) ([]*AdminAssignment, error) {
	return s.read(ctx).ListAssignments(ctx, opts)
}

func (s *tenantStoresAdminStorage) GetUserAssignments(ctx context.Context, userID uint64) ([]*AdminAssignment, error) {
	return s.read(ctx).GetUserAssignments(ctx, userID)
}

func (s *tenantStoresAdminStorage) GetAssignmentVersion(ctx context.Context, id string) (*AdminAssignment, []byte, error) {
	return s.read(ctx).GetAssignmentVersion(ctx, id)
}

func (s *tenantStoresAdminStorage) SwapAssignment(ctx context.Context, a *AdminAssignment, version []byte) ([]byte, bool, error) {
	return s.of(ctx).SwapAssignment(ctx, a, version)
}

func (s *tenantStoresAdminStorage) DeleteAssignmentVersion(ctx context.Context, id string, version []byte) (bool, error) {
	return s.of(ctx).DeleteAssignmentVersion(ctx, id, version)
}

func (s *tenantStoresAdminStorage) ConditionalWrites() error { return nil }

func newTenantStoresManager(t *testing.T) (*AdminManager, *tenantStoresAdminStorage) {
	t.Helper()
	storage := newTenantStoresAdminStorage()
	m, err := NewAdminManager(AdminManagerOptions{
		AdminStorage:         storage,
		ImpersonationStorage: NewMemoryImpersonationStorage(),
		AuditLogger:          NewNodeAuditLogger(qrdbsdk.NewAuditRingBuffer(1000)),
	})
	require.NoError(t, err)
	return m, storage
}

// putAssignment stores an active assignment directly in tenant's store.
func putAssignment(t *testing.T, storage *tenantStoresAdminStorage, tenant, id string, tenantIDs []string) {
	t.Helper()
	ctx := tenantctx.WithTenant(context.Background(), tenant)
	if tenantctx.IsSystem(tenant) {
		ctx = tenantctx.WithSystem(context.Background())
	}
	require.NoError(t, storage.CreateAssignment(ctx, &AdminAssignment{
		ID:          id,
		UserID:      60001,
		AdminRole:   AdminRoleUserAdmin,
		TenantIDs:   tenantIDs,
		Permissions: []AdminPermission{PermUserRead},
		Active:      true,
		GrantedBy:   "test",
	}))
}

// A tenant caller's check of another tenant is refused before any store
// is read: that tenant's store sees no read.
func TestCheckPermission_ScopeBeforeStoreRead(t *testing.T) {
	m, storage := newTenantStoresManager(t)
	putAssignment(t, storage, "tenant-2", "t2-grant", []string{"tenant-2"})

	_, err := m.CheckPermission(tenantCtx("tenant-1"), &AdminCheckRequest{
		UserID: 60001, Permission: PermUserRead, TenantID: "tenant-2",
	})
	requireForbidden(t, err)
	assert.NotContains(t, storage.readTenants(), "tenant-2", "an out-of-scope check must not read the tenant's store")

	// The system still checks in any tenant.
	resp, err := m.CheckPermission(tenantctx.WithSystem(context.Background()), &AdminCheckRequest{
		UserID: 60001, Permission: PermUserRead, TenantID: "tenant-2",
	})
	require.NoError(t, err)
	assert.True(t, resp.Allowed, "reason: %s", resp.Reason)
}

// A revoked shared grant stays revoked: a copy of it read through the
// tenant's store does not grant once the system's record is inactive.
func TestCheckPermission_RevokedSharedGrantStaysRevoked(t *testing.T) {
	m, storage := newTenantStoresManager(t)
	putAssignment(t, storage, tenantctx.SystemTenantID, "shared-grant", []string{"tenant-1"})
	putAssignment(t, storage, "tenant-1", "shared-grant", []string{"tenant-1"})
	req := &AdminCheckRequest{UserID: 60001, Permission: PermUserRead, TenantID: "tenant-1"}

	resp, err := m.CheckPermission(tenantCtx("tenant-1"), req)
	require.NoError(t, err)
	require.True(t, resp.Allowed, "reason: %s", resp.Reason)

	sys := tenantctx.WithSystem(context.Background())
	inactive := false
	_, err = m.UpdateAssignment(sys, "shared-grant", UpdateAdminAssignmentOptions{Active: &inactive})
	require.NoError(t, err)

	resp, err = m.CheckPermission(tenantCtx("tenant-1"), req)
	require.NoError(t, err)
	assert.False(t, resp.Allowed, "a revoked shared grant must not grant: %s", resp.Reason)
}

// A grant the caller may see is explained even when a hidden grant (one
// shared with another tenant) also grants and is weighed first.
func TestCheckPermission_VisibleGrantExplained(t *testing.T) {
	m, storage := newTenantStoresManager(t)
	putAssignment(t, storage, tenantctx.SystemTenantID, "hidden-grant", []string{"tenant-1", "tenant-2"})
	putAssignment(t, storage, "tenant-1", "visible-grant", []string{"tenant-1"})

	resp, err := m.CheckPermission(tenantCtx("tenant-1"), &AdminCheckRequest{
		UserID: 60001, Permission: PermUserRead, TenantID: "tenant-1",
	})
	require.NoError(t, err)
	require.True(t, resp.Allowed, "reason: %s", resp.Reason)
	assert.Equal(t, "visible-grant", resp.AssignmentID, "the visible grant must be explained")
	assert.Equal(t, AdminRoleUserAdmin, resp.AdminRole)
}

// An unbound caller is refused before any store is read, and a tenant
// caller that names no tenant checks in its own: a grant for another tenant
// does not answer it (finding 2 of the #3484 review).
func TestCheckPermission_CallerAndTargetSettled(t *testing.T) {
	m, storage := newTenantStoresManager(t)
	putAssignment(t, storage, tenantctx.SystemTenantID, "t2-grant", []string{"tenant-2"})

	_, err := m.CheckPermission(context.Background(), &AdminCheckRequest{
		UserID: 60001, Permission: PermUserRead, TenantID: "tenant-2",
	})
	require.Error(t, err, "an unbound check must be refused")
	assert.Empty(t, storage.readTenants(), "an unbound check must read no store")

	resp, err := m.CheckPermission(tenantCtx("tenant-1"), &AdminCheckRequest{
		UserID: 60001, Permission: PermUserRead,
	})
	require.NoError(t, err)
	assert.False(t, resp.Allowed, "a tenant-2 grant must not answer tenant-1's check: %s", resp.Reason)
	assert.Empty(t, resp.AssignmentID)

	resp, err = m.CheckPermission(tenantCtx("tenant-2"), &AdminCheckRequest{
		UserID: 60001, Permission: PermUserRead,
	})
	require.NoError(t, err)
	assert.True(t, resp.Allowed, "an omitted tenant is the caller's own: %s", resp.Reason)
}

// A grant the system makes for a tenant lives in the system store; the
// tenant the check names it to finds, lists, updates and revokes it there
// (finding 4 of the #3484 review).
func TestAssignment_SystemGrantManagedByItsTenant(t *testing.T) {
	m, _ := newTenantStoresManager(t)
	sys := tenantctx.WithSystem(context.Background())
	grant, err := m.CreateAssignment(sys, CreateAdminAssignmentOptions{
		UserID: 60001, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1"},
		Permissions: []AdminPermission{PermUserRead}, GrantedBy: "test",
	})
	require.NoError(t, err)
	t1 := tenantCtx("tenant-1")
	req := &AdminCheckRequest{UserID: 60001, Permission: PermUserRead, TenantID: "tenant-1"}

	resp, err := m.CheckPermission(t1, req)
	require.NoError(t, err)
	require.True(t, resp.Allowed, "reason: %s", resp.Reason)
	require.Equal(t, grant.ID, resp.AssignmentID)

	got, err := m.GetAssignmentForCaller(t1, grant.ID)
	require.NoError(t, err)
	assert.Equal(t, grant.ID, got.ID)

	listed, err := m.ListAssignmentsForCaller(t1, ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, grant.ID, listed[0].ID)

	inactive := false
	_, err = m.UpdateAssignment(t1, grant.ID, UpdateAdminAssignmentOptions{Active: &inactive})
	require.NoError(t, err)
	resp, err = m.CheckPermission(t1, req)
	require.NoError(t, err)
	assert.False(t, resp.Allowed, "the tenant's revocation must hold: %s", resp.Reason)

	require.NoError(t, m.DeleteAssignmentForCaller(t1, grant.ID))
	_, err = m.GetAssignment(sys, grant.ID)
	assert.ErrorIs(t, err, ErrAdminAssignmentNotFound, "the tenant's delete must remove the system record")

	// Another tenant still cannot reach it.
	other, err := m.CreateAssignment(sys, CreateAdminAssignmentOptions{
		UserID: 60001, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1"},
		Permissions: []AdminPermission{PermUserRead}, GrantedBy: "test",
	})
	require.NoError(t, err)
	_, err = m.GetAssignmentForCaller(tenantCtx("tenant-2"), other.ID)
	assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)
	assert.ErrorIs(t, m.DeleteAssignmentForCaller(tenantCtx("tenant-2"), other.ID), ErrAdminAssignmentNotFound)
	listed, err = m.ListAssignmentsForCaller(tenantCtx("tenant-2"), ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	assert.Empty(t, listed)
}

// Deleting the system record of a shared grant removes its tenant copy too,
// so the copy does not grant once the system record is gone (finding 5 of
// the #3484 review).
func TestCheckPermission_DeletedSharedGrantStaysRevoked(t *testing.T) {
	for _, by := range []string{"system", "tenant"} {
		t.Run(by, func(t *testing.T) {
			m, storage := newTenantStoresManager(t)
			putAssignment(t, storage, tenantctx.SystemTenantID, "shared-grant", []string{"tenant-1"})
			putAssignment(t, storage, "tenant-1", "shared-grant", []string{"tenant-1"})
			req := &AdminCheckRequest{UserID: 60001, Permission: PermUserRead, TenantID: "tenant-1"}

			resp, err := m.CheckPermission(tenantCtx("tenant-1"), req)
			require.NoError(t, err)
			require.True(t, resp.Allowed, "reason: %s", resp.Reason)

			ctx := tenantctx.WithSystem(context.Background())
			if by == "tenant" {
				ctx = tenantCtx("tenant-1")
			}
			require.NoError(t, m.DeleteAssignment(ctx, "shared-grant"))

			resp, err = m.CheckPermission(tenantCtx("tenant-1"), req)
			require.NoError(t, err)
			assert.False(t, resp.Allowed, "a deleted shared grant must not grant: %s", resp.Reason)
		})
	}
}

// A grant moved to another tenant and then deleted stays revoked in the
// tenant it was moved from, whose store still holds a copy the deleted
// record no longer names.
func TestCheckPermission_DeletedMovedGrantStaysRevoked(t *testing.T) {
	m, storage := newTenantStoresManager(t)
	sys := tenantctx.WithSystem(context.Background())
	putAssignment(t, storage, tenantctx.SystemTenantID, "grant", []string{"tenant-1"})
	putAssignment(t, storage, "tenant-1", "grant", []string{"tenant-1"})
	allowed := func(tenant string) bool {
		resp, err := m.CheckPermission(tenantCtx(tenant), &AdminCheckRequest{UserID: 60001, Permission: PermUserRead})
		require.NoError(t, err)
		return resp.Allowed
	}
	require.True(t, allowed("tenant-1"))

	_, err := m.UpdateAssignment(sys, "grant", UpdateAdminAssignmentOptions{TenantIDs: []string{"tenant-2"}})
	require.NoError(t, err)
	assert.False(t, allowed("tenant-1"), "a moved grant must not grant in its former tenant")
	assert.True(t, allowed("tenant-2"))

	require.NoError(t, m.DeleteAssignment(sys, "grant"))
	assert.False(t, allowed("tenant-1"), "deleting a moved grant restored it in its former tenant")
	assert.False(t, allowed("tenant-2"))

	// The former tenant can neither find nor bring back its stale copy.
	t1 := tenantCtx("tenant-1")
	_, err = m.GetAssignment(t1, "grant")
	assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)
	active := true
	_, err = m.UpdateAssignment(t1, "grant", UpdateAdminAssignmentOptions{Active: &active})
	assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)
	for _, ctx := range []context.Context{t1, tenantCtx("tenant-2"), sys} {
		listed, err := m.ListAssignments(ctx, ListAdminAssignmentsOptions{})
		require.NoError(t, err)
		assert.Empty(t, listed)
	}
}

// A listing's filters judge the system record of an assignment, never a
// tenant copy the record has overtaken, and its pages are cut after that.
func TestListAssignments_SystemRecordDecidesFilters(t *testing.T) {
	m, storage := newTenantStoresManager(t)
	sys := tenantctx.WithSystem(context.Background())
	for _, id := range []string{"a-stale", "b-stale"} {
		putAssignment(t, storage, tenantctx.SystemTenantID, id, []string{"tenant-1"})
		putAssignment(t, storage, "tenant-1", id, []string{"tenant-1"})
	}
	putAssignment(t, storage, "tenant-1", "own", []string{"tenant-1"})
	inactive, role := false, AdminRoleReadOnly
	for _, id := range []string{"a-stale", "b-stale"} {
		_, err := m.UpdateAssignment(sys, id, UpdateAdminAssignmentOptions{Active: &inactive, AdminRole: &role})
		require.NoError(t, err)
	}

	for name, tc := range map[string]struct {
		opts ListAdminAssignmentsOptions
		want []string
	}{
		"active only":            {ListAdminAssignmentsOptions{ActiveOnly: true}, []string{"own"}},
		"active only, one page":  {ListAdminAssignmentsOptions{ActiveOnly: true, Limit: 1}, []string{"own"}},
		"active only, next page": {ListAdminAssignmentsOptions{ActiveOnly: true, Limit: 1, Offset: 1}, []string{}},
		"former role":            {ListAdminAssignmentsOptions{AdminRole: AdminRoleUserAdmin}, []string{"own"}},
		"current role":           {ListAdminAssignmentsOptions{AdminRole: AdminRoleReadOnly}, []string{"a-stale", "b-stale"}},
		"no filter":              {ListAdminAssignmentsOptions{}, []string{"a-stale", "b-stale", "own"}},
	} {
		t.Run(name, func(t *testing.T) {
			listed, err := m.ListAssignments(tenantCtx("tenant-1"), tc.opts)
			require.NoError(t, err)
			ids := []string{}
			for _, a := range listed {
				ids = append(ids, a.ID)
			}
			assert.ElementsMatch(t, tc.want, ids)
		})
	}
}
