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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newReachTestManager returns a manager holding one tenant_a assignment and
// one live tenant_a impersonation session.
func newReachTestManager(t *testing.T) (*AdminManager, *AdminAssignment, *ImpersonationSession) {
	t.Helper()
	ctx := context.Background()
	imp := NewMemoryImpersonationStorage()
	mgr, err := NewAdminManager(AdminManagerOptions{
		AdminStorage:         NewMemoryAdminStorage(),
		ImpersonationStorage: imp,
	})
	require.NoError(t, err)

	assignment, err := mgr.CreateAssignment(ctx, CreateAdminAssignmentOptions{
		UserID:      71100,
		AdminRole:   AdminRoleTenantAdmin,
		TenantIDs:   []string{"tenant_a"},
		Permissions: []AdminPermission{PermUserRead},
		GrantedBy:   "system",
	})
	require.NoError(t, err)

	session := &ImpersonationSession{
		ID:           "reach-session",
		AdminUserID:  71100,
		TargetUserID: 71101,
		TenantID:     "tenant_a",
		Reason:       "support ticket",
		StartedAt:    time.Now().UTC(),
		ExpiresAt:    time.Now().UTC().Add(time.Hour),
	}
	require.NoError(t, imp.CreateImpersonationSession(ctx, session))
	return mgr, assignment, session
}

// onlyAssignmentTenant is a reach guard that admits assignments scoped to
// tenant b alone.
func onlyAssignmentTenant(b string) func(*AdminAssignment) bool {
	return func(a *AdminAssignment) bool {
		return len(a.TenantIDs) == 1 && a.TenantIDs[0] == b
	}
}

// TestAdminManager_ReachGuardRefusesOutOfScopeRecords pins that the guarded
// update, delete and end-impersonation calls answer not-found for a record
// the guard does not admit, and leave that record untouched, while a guard
// that admits it lets the write through.
func TestAdminManager_ReachGuardRefusesOutOfScopeRecords(t *testing.T) {
	ctx := context.Background()

	t.Run("update refused", func(t *testing.T) {
		mgr, assignment, _ := newReachTestManager(t)
		inactive := false

		_, err := mgr.UpdateAssignmentIf(ctx, assignment.ID,
			UpdateAdminAssignmentOptions{Active: &inactive}, onlyAssignmentTenant("tenant_b"))

		assert.True(t, errors.Is(err, ErrAdminAssignmentNotFound), "got %v", err)
		stored, err := mgr.GetAssignment(ctx, assignment.ID)
		require.NoError(t, err)
		assert.True(t, stored.Active, "a refused update changed the assignment")
	})

	t.Run("update admitted", func(t *testing.T) {
		mgr, assignment, _ := newReachTestManager(t)
		inactive := false

		updated, err := mgr.UpdateAssignmentIf(ctx, assignment.ID,
			UpdateAdminAssignmentOptions{Active: &inactive}, onlyAssignmentTenant("tenant_a"))

		require.NoError(t, err)
		assert.False(t, updated.Active)
	})

	t.Run("delete refused", func(t *testing.T) {
		mgr, assignment, _ := newReachTestManager(t)

		err := mgr.DeleteAssignmentIf(ctx, assignment.ID, onlyAssignmentTenant("tenant_b"))

		assert.True(t, errors.Is(err, ErrAdminAssignmentNotFound), "got %v", err)
		_, err = mgr.GetAssignment(ctx, assignment.ID)
		assert.NoError(t, err, "a refused delete removed the assignment")
	})

	t.Run("delete admitted", func(t *testing.T) {
		mgr, assignment, _ := newReachTestManager(t)

		require.NoError(t, mgr.DeleteAssignmentIf(ctx, assignment.ID, onlyAssignmentTenant("tenant_a")))

		_, err := mgr.GetAssignment(ctx, assignment.ID)
		assert.Error(t, err)
	})

	t.Run("end impersonation refused", func(t *testing.T) {
		mgr, _, session := newReachTestManager(t)

		err := mgr.EndImpersonationIf(ctx, session.ID, func(s *ImpersonationSession) bool {
			return s.TenantID == "tenant_b"
		})

		assert.True(t, errors.Is(err, ErrImpersonationSessionNotFound), "got %v", err)
		stored, err := mgr.GetImpersonationSession(ctx, session.ID)
		require.NoError(t, err)
		assert.Nil(t, stored.EndedAt, "a refused end stopped the session")
	})

	t.Run("end impersonation admitted", func(t *testing.T) {
		mgr, _, session := newReachTestManager(t)

		require.NoError(t, mgr.EndImpersonationIf(ctx, session.ID, func(s *ImpersonationSession) bool {
			return s.TenantID == "tenant_a"
		}))

		stored, err := mgr.GetImpersonationSession(ctx, session.ID)
		require.NoError(t, err)
		assert.NotNil(t, stored.EndedAt)
	})
}
