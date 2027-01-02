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

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// errAuditSinkDown is the error the failing logger returns.
var errAuditSinkDown = errors.New("audit sink down")

// failingAuditLogger records like mockAuditLogger until fail is set, then
// refuses every write.
type failingAuditLogger struct {
	mockAuditLogger
	fail bool
}

func (l *failingAuditLogger) Log(ctx context.Context, event *AuditEvent) error {
	if l.fail {
		return errAuditSinkDown
	}
	return l.mockAuditLogger.Log(ctx, event)
}

func newAuditFailureTestManager(t *testing.T) (*AdminManager, *failingAuditLogger) {
	t.Helper()
	logger := &failingAuditLogger{}
	manager, err := NewAdminManager(AdminManagerOptions{
		AdminStorage:         NewMemoryAdminStorage(),
		ImpersonationStorage: NewMemoryImpersonationStorage(),
		AuditLogger:          logger,
		TargetResolver: &mapTargetResolver{users: map[string]map[uint64]bool{
			"tenant-1": {50001: true},
		}},
	})
	require.NoError(t, err)
	return manager, logger
}

// TestAdminManager_AuditFailure proves an admin change whose synchronous
// audit write fails is undone and reported, never left standing unrecorded.
func TestAdminManager_AuditFailure(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())

	t.Run("Create", func(t *testing.T) {
		manager, logger := newAuditFailureTestManager(t)
		logger.fail = true

		got, err := manager.CreateAssignment(ctx, CreateAdminAssignmentOptions{
			UserID:    40001,
			AdminRole: AdminRoleTenantAdmin,
			TenantIDs: []string{"tenant-1"},
			GrantedBy: "system",
		})
		require.Error(t, err)
		require.True(t, errors.Is(err, errAuditSinkDown), "got %v", err)
		require.Nil(t, got)

		list, err := manager.ListAssignments(ctx, ListAdminAssignmentsOptions{})
		require.NoError(t, err)
		require.Empty(t, list, "the unrecorded grant must be removed")
	})

	t.Run("Update", func(t *testing.T) {
		manager, logger := newAuditFailureTestManager(t)
		created, err := manager.CreateAssignment(ctx, CreateAdminAssignmentOptions{
			UserID:    40002,
			AdminRole: AdminRoleTenantAdmin,
			TenantIDs: []string{"tenant-1"},
			GrantedBy: "system",
			Metadata:  map[string]string{"k": "before"},
		})
		require.NoError(t, err)
		logger.fail = true

		role := AdminRoleSuperAdmin
		got, err := manager.UpdateAssignment(ctx, created.ID, UpdateAdminAssignmentOptions{
			AdminRole: &role,
			Metadata:  map[string]string{"k": "after", "extra": "x"},
		})
		require.Error(t, err)
		require.True(t, errors.Is(err, errAuditSinkDown), "got %v", err)
		require.Nil(t, got)

		stored, err := manager.GetAssignment(ctx, created.ID)
		require.NoError(t, err)
		require.Equal(t, AdminRoleTenantAdmin, stored.AdminRole)
		require.Equal(t, map[string]string{"k": "before"}, stored.Metadata)
	})

	t.Run("Delete", func(t *testing.T) {
		manager, logger := newAuditFailureTestManager(t)
		created, err := manager.CreateAssignment(ctx, CreateAdminAssignmentOptions{
			UserID:    40003,
			AdminRole: AdminRoleTenantAdmin,
			TenantIDs: []string{"tenant-1"},
			GrantedBy: "system",
		})
		require.NoError(t, err)
		logger.fail = true

		err = manager.DeleteAssignment(ctx, created.ID)
		require.Error(t, err)
		require.True(t, errors.Is(err, errAuditSinkDown), "got %v", err)

		stored, err := manager.GetAssignment(ctx, created.ID)
		require.NoError(t, err)
		require.Equal(t, uint64(40003), stored.UserID)
	})

	t.Run("StartImpersonation", func(t *testing.T) {
		manager, logger := newAuditFailureTestManager(t)
		_, err := manager.CreateAssignment(ctx, CreateAdminAssignmentOptions{
			UserID:    30010,
			AdminRole: AdminRoleSuperAdmin,
			TenantIDs: []string{"tenant-1"},
			GrantedBy: "owner:break-glass",
		})
		require.NoError(t, err)
		logger.fail = true

		session, err := manager.StartImpersonation(ctxWithActor(30010), &StartImpersonationOptions{
			TargetUserID: 50001,
			TenantID:     "tenant-1",
			Reason:       "audit failure test",
		})
		require.Error(t, err)
		require.True(t, errors.Is(err, errAuditSinkDown), "got %v", err)
		require.Nil(t, session)

		active, err := manager.GetActiveImpersonations(ctx, 30010)
		require.NoError(t, err)
		require.Empty(t, active, "the unrecorded session must not stay active")
	})
}
