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

func newTenantStoresManager(t *testing.T) (*AdminManager, *tenantStoresAdminStorage) {
	t.Helper()
	storage := newTenantStoresAdminStorage()
	m, err := NewAdminManager(AdminManagerOptions{
		AdminStorage:         storage,
		ImpersonationStorage: NewMemoryImpersonationStorage(),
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
