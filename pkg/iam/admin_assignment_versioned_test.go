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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newVersionedTestManager is a manager over storage with an audit logger
// that runs onLog, when set, in place of the write.
func newVersionedTestManager(t *testing.T, storage AdminStorage) (*AdminManager, *hookAuditLogger) {
	t.Helper()
	logger := &hookAuditLogger{}
	m, err := NewAdminManager(AdminManagerOptions{
		AdminStorage:         storage,
		ImpersonationStorage: NewMemoryImpersonationStorage(),
		AuditLogger:          logger,
	})
	require.NoError(t, err)
	return m, logger
}

type hookAuditLogger struct {
	mockAuditLogger
	onLog func() error
}

func (l *hookAuditLogger) Log(ctx context.Context, event *AuditEvent) error {
	if l.onLog != nil {
		return l.onLog()
	}
	return l.mockAuditLogger.Log(ctx, event)
}

func storeGrant(t *testing.T, storage AdminStorage, id string, tenantIDs ...string) {
	t.Helper()
	require.NoError(t, storage.CreateAssignment(tenantctx.WithSystem(context.Background()), &AdminAssignment{
		ID: id, UserID: 60001, AdminRole: AdminRoleUserAdmin, TenantIDs: tenantIDs,
		Permissions: []AdminPermission{PermUserRead}, Active: true, GrantedBy: "test",
	}))
}

func storedGrant(t *testing.T, storage AdminStorage, id string) *AdminAssignment {
	t.Helper()
	a, err := storage.GetAssignment(tenantctx.WithSystem(context.Background()), id)
	require.NoError(t, err)
	return a
}

// revokeOnCheckReadStorage revokes every assignment it lists for a check
// once it has read them, as another server would between the check's read
// and its LastUsedAt write.
type revokeOnCheckReadStorage struct{ *MemoryAdminStorage }

func (s revokeOnCheckReadStorage) GetUserAssignments(ctx context.Context, userID uint64) ([]*AdminAssignment, error) {
	read, err := s.MemoryAdminStorage.GetUserAssignments(ctx, userID)
	for _, a := range read {
		revoked := *a
		revoked.Active = false
		if err := s.UpdateAssignment(ctx, &revoked); err != nil {
			return nil, err
		}
	}
	return read, err
}

// Recording a grant's use changes its LastUsedAt alone: a revocation
// written after the check read the grant stands.
func TestCheckPermission_RecordingUseKeepsRevocation(t *testing.T) {
	storage := revokeOnCheckReadStorage{NewMemoryAdminStorage()}
	storeGrant(t, storage, "grant", "tenant-1")
	m, _ := newVersionedTestManager(t, storage)

	resp, err := m.CheckPermission(tenantCtx("tenant-1"), &AdminCheckRequest{UserID: 60001, Permission: PermUserRead})
	require.NoError(t, err)
	require.True(t, resp.Allowed, resp.Reason)

	stored := storedGrant(t, storage, "grant")
	assert.False(t, stored.Active, "the check's use record restored a revoked grant")
	assert.NotNil(t, stored.LastUsedAt, "the use was not recorded")
}

// An update whose audit write fails never took effect: a permission check on
// another server while the record is written, which records the grant's use,
// neither sees the new permission nor makes it stand.
func TestUpdateAssignment_AuditFailureWithConcurrentCheck(t *testing.T) {
	storage := NewMemoryAdminStorage()
	storeGrant(t, storage, "grant", "tenant-1")
	m, logger := newVersionedTestManager(t, storage)
	other, _ := newVersionedTestManager(t, storage)
	sys := tenantctx.WithSystem(context.Background())
	check := func(permission AdminPermission) bool {
		resp, err := other.CheckPermission(tenantCtx("tenant-1"), &AdminCheckRequest{UserID: 60001, Permission: permission})
		require.NoError(t, err)
		return resp.Allowed
	}
	logger.onLog = func() error {
		assert.True(t, check(PermUserRead))
		assert.False(t, check(PermAuditDelete), "an unrecorded permission must not grant")
		return errAuditSinkDown
	}

	_, err := m.UpdateAssignment(sys, "grant", UpdateAdminAssignmentOptions{Permissions: []AdminPermission{PermUserRead, PermAuditDelete}})
	require.ErrorIs(t, err, errAuditSinkDown)
	stored := storedGrant(t, storage, "grant")
	assert.Equal(t, []AdminPermission{PermUserRead}, stored.Permissions)
	assert.NotNil(t, stored.LastUsedAt, "the check must have recorded its use")
	assert.False(t, check(PermAuditDelete))
}

// The assignment an update returns, and the values it was given, are the
// caller's: changing them leaves the stored grant as it was audited.
func TestUpdateAssignment_ResultIsDetached(t *testing.T) {
	storage := NewMemoryAdminStorage()
	storeGrant(t, storage, "grant", "tenant-1")
	m, _ := newVersionedTestManager(t, storage)
	expires := time.Now().UTC().Add(time.Hour)
	opts := UpdateAdminAssignmentOptions{
		TenantIDs:         []string{"tenant-1"},
		Permissions:       []AdminPermission{PermUserRead},
		DeniedPermissions: []AdminPermission{PermUserDelete},
		Metadata:          map[string]string{"k": "v"},
		ExpiresAt:         &expires,
	}

	updated, err := m.UpdateAssignment(tenantctx.WithSystem(context.Background()), "grant", opts)
	require.NoError(t, err)
	want := storedGrant(t, storage, "grant")

	updated.TenantIDs[0] = "tenant-2"
	updated.Permissions[0] = PermUserUpdate
	updated.DeniedPermissions[0] = PermUserRead
	updated.Metadata["k"] = "changed"
	*updated.ExpiresAt = expires.Add(24 * time.Hour)
	updated.Active = false

	got := storedGrant(t, storage, "grant")
	assert.Equal(t, want, got)
	assert.Equal(t, []string{"tenant-1"}, got.TenantIDs)
	assert.Equal(t, []AdminPermission{PermUserRead}, got.Permissions)
	assert.Equal(t, map[string]string{"k": "v"}, got.Metadata)
}

// A manager is refused a store that could keep a grant but not revoke it:
// one without conditional writes, or over a KV store that lacks either of
// them.
func TestNewAdminManager_RefusesStoreWithoutConditionalWrites(t *testing.T) {
	kv := newMockKVStore().(*mockKVStore)
	type swapper interface {
		CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
	}
	for name, tc := range map[string]struct {
		storage AdminStorage
		refused bool
	}{
		"no capability":   {struct{ AdminStorage }{NewMemoryAdminStorage()}, true},
		"KV with neither": {NewBackendAdminStorage(struct{ interfaces.KVStore }{kv}), true},
		"KV without swap": {NewBackendAdminStorage(swaplessKV{kv, kv, kv}), true},
		"KV without delete": {NewBackendAdminStorage(struct {
			interfaces.KVStore
			swapper
		}{kv, swapMockKVStore{kv}}), true},
		"KV with both": {NewBackendAdminStorage(casMockKVStore{swapMockKVStore{kv}}), false},
		"memory":       {NewMemoryAdminStorage(), false},
	} {
		t.Run(name, func(t *testing.T) {
			m, err := NewAdminManager(AdminManagerOptions{
				AdminStorage:         tc.storage,
				ImpersonationStorage: NewMemoryImpersonationStorage(),
				AuditLogger:          &mockAuditLogger{},
			})
			if !tc.refused {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Nil(t, m)
			assert.Contains(t, err.Error(), "no conditional write")
		})
	}
}

// moveOnVersionReadStorage moves the assignment to tenant-2 once, right
// after a delete read its version, as another server would.
type moveOnVersionReadStorage struct {
	*MemoryAdminStorage
	moved *bool
}

func (s moveOnVersionReadStorage) GetAssignmentVersion(ctx context.Context, id string) (*AdminAssignment, []byte, error) {
	a, version, err := s.MemoryAdminStorage.GetAssignmentVersion(ctx, id)
	if err == nil && !*s.moved {
		*s.moved = true
		moved := *a
		moved.TenantIDs = []string{"tenant-2"}
		if err := s.UpdateAssignment(ctx, &moved); err != nil {
			return nil, nil, err
		}
	}
	return a, version, err
}

// A tenant-scoped delete removes only the version it checked: an
// assignment moved to another tenant meanwhile is checked again and kept.
func TestDeleteAssignmentForCaller_RechecksMovedAssignment(t *testing.T) {
	storage := moveOnVersionReadStorage{MemoryAdminStorage: NewMemoryAdminStorage(), moved: new(bool)}
	storeGrant(t, storage, "grant", "tenant-1")
	m, _ := newVersionedTestManager(t, storage)

	err := m.DeleteAssignmentForCaller(tenantCtx("tenant-1"), "grant")
	require.True(t, errors.Is(err, ErrAdminAssignmentNotFound), "got %v", err)
	assert.Equal(t, []string{"tenant-2"}, storedGrant(t, storage, "grant").TenantIDs)
}
