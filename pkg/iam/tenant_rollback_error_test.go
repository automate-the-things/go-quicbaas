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
)

// failingRoleSeeder fails every role seed with err.
type failingRoleSeeder struct{ err error }

func (s failingRoleSeeder) SeedBuiltInRoles(context.Context, string) error { return s.err }

func (s failingRoleSeeder) DeleteBuiltInRoles(context.Context, string) error { return nil }

// deleteFailingTenantStorage is the mock storage whose DeleteTenant fails,
// so a creation's rollback cannot remove the tenant record.
type deleteFailingTenantStorage struct {
	*mockTenantStorage
	err error
}

func (s *deleteFailingTenantStorage) DeleteTenant(context.Context, string) error { return s.err }

// TestCreateTenant_RollbackFailureIsTyped proves a role-seed failure whose
// rollback fails carries a *TenantRollbackError, and one whose rollback is
// clean does not, so a caller can tell a replayable failure from one that
// may have left the tenant behind.
func TestCreateTenant_RollbackFailureIsTyped(t *testing.T) {
	seedErr := errors.New("seed met a leader election")
	deleteErr := errors.New("tenant delete failed")

	t.Run("rollback_failed", func(t *testing.T) {
		mgr := NewDefaultTenantManager(&deleteFailingTenantStorage{mockTenantStorage: newMockTenantStorage(), err: deleteErr})
		mgr.SetRoleSeeder(failingRoleSeeder{err: seedErr})

		_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "burnin", Name: "Burn-in"})
		var rollbackErr *TenantRollbackError
		if !errors.As(err, &rollbackErr) {
			t.Fatalf("CreateTenant error = %v, want a *TenantRollbackError", err)
		}
		if rollbackErr.TenantID != "burnin" {
			t.Errorf("TenantID = %q, want burnin", rollbackErr.TenantID)
		}
		if !errors.Is(err, seedErr) || !errors.Is(err, deleteErr) {
			t.Errorf("CreateTenant error = %v, want it to wrap the seed and the delete failure", err)
		}
	})

	t.Run("rollback_clean", func(t *testing.T) {
		mgr := newTestTenantManager()
		mgr.SetRoleSeeder(failingRoleSeeder{err: seedErr})

		_, err := mgr.CreateTenant(context.Background(), CreateTenantOptions{ID: "burnin", Name: "Burn-in"})
		if !errors.Is(err, seedErr) {
			t.Fatalf("CreateTenant error = %v, want it to wrap the seed cause", err)
		}
		var rollbackErr *TenantRollbackError
		if errors.As(err, &rollbackErr) {
			t.Fatalf("CreateTenant error = %v carries a *TenantRollbackError after a clean rollback", err)
		}
	})
}
