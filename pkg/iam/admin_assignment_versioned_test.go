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

// An update whose audit write fails is undone only over the version it
// wrote: a revocation another server wrote meanwhile stands.
func TestUpdateAssignment_AuditRollbackKeepsLaterChange(t *testing.T) {
	storage := NewMemoryAdminStorage()
	storeGrant(t, storage, "grant", "tenant-1")
	m, logger := newVersionedTestManager(t, storage)
	sys := tenantctx.WithSystem(context.Background())
	logger.onLog = func() error {
		revoked := *storedGrant(t, storage, "grant")
		revoked.Active = false
		require.NoError(t, storage.UpdateAssignment(sys, &revoked))
		return errAuditSinkDown
	}

	_, err := m.UpdateAssignment(sys, "grant", UpdateAdminAssignmentOptions{Permissions: []AdminPermission{PermUserRead, PermUserUpdate}})
	require.ErrorIs(t, err, errAuditSinkDown)
	stored := storedGrant(t, storage, "grant")
	assert.False(t, stored.Active, "the rollback undid a later revocation")

	// With no later write, the rollback restores the record.
	logger.onLog = func() error { return errAuditSinkDown }
	_, err = m.UpdateAssignment(sys, "grant", UpdateAdminAssignmentOptions{Permissions: []AdminPermission{PermUserUpdate}})
	require.ErrorIs(t, err, errAuditSinkDown)
	assert.Equal(t, []AdminPermission{PermUserRead, PermUserUpdate}, storedGrant(t, storage, "grant").Permissions)
}

// A store without conditional writes is refused an update or a delete,
// never written unconditionally.
func TestAssignmentWrites_RefusedWithoutConditionalStore(t *testing.T) {
	inner := NewMemoryAdminStorage()
	storeGrant(t, inner, "grant", "tenant-1")
	m, _ := newVersionedTestManager(t, struct{ AdminStorage }{inner})
	inactive := false
	sys := tenantctx.WithSystem(context.Background())

	for name, write := range map[string]func() error{
		"update": func() error {
			_, err := m.UpdateAssignment(sys, "grant", UpdateAdminAssignmentOptions{Active: &inactive})
			return err
		},
		"caller update": func() error {
			_, err := m.UpdateAssignmentForCaller(tenantCtx("tenant-1"), "grant", UpdateAdminAssignmentOptions{Active: &inactive})
			return err
		},
		"delete":        func() error { return m.DeleteAssignment(sys, "grant") },
		"caller delete": func() error { return m.DeleteAssignmentForCaller(tenantCtx("tenant-1"), "grant") },
	} {
		err := write()
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "no conditional write", name)
	}
	assert.True(t, storedGrant(t, inner, "grant").Active)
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
