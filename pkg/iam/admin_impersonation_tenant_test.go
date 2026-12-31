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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newImpersonationTenantFixture seeds one active session in tenant-a and one
// in tenant-b, both started by admin 7.
func newImpersonationTenantFixture(t *testing.T) *AdminManager {
	t.Helper()
	store := NewMemoryImpersonationStorage()
	manager, err := NewAdminManager(AdminManagerOptions{
		AdminStorage:         NewMemoryAdminStorage(),
		ImpersonationStorage: store,
		AuditLogger:          &mockAuditLogger{},
		TargetResolver:       allowAllTargetResolver{},
	})
	require.NoError(t, err)
	now := time.Now().UTC()
	for _, s := range []*ImpersonationSession{
		{ID: "sess-a", AdminUserID: 7, TargetUserID: 11, TenantID: "tenant-a", Reason: "r", StartedAt: now, ExpiresAt: now.Add(time.Hour)},
		{ID: "sess-b", AdminUserID: 7, TargetUserID: 12, TenantID: "tenant-b", Reason: "r", StartedAt: now, ExpiresAt: now.Add(time.Hour)},
	} {
		require.NoError(t, store.CreateImpersonationSession(context.Background(), s))
	}
	return manager
}

func sessionIDs(sessions []*ImpersonationSession) []string {
	ids := make([]string, 0, len(sessions))
	for _, s := range sessions {
		ids = append(ids, s.ID)
	}
	return ids
}

// TestAdminManager_ImpersonationConfinedToTenant pins #2745: a tenant caller
// neither reads, lists nor ends another tenant's impersonation session.
func TestAdminManager_ImpersonationConfinedToTenant(t *testing.T) {
	manager := newImpersonationTenantFixture(t)
	ctxA := tenantctx.WithTenant(context.Background(), "tenant-a")

	_, err := manager.GetImpersonationSession(ctxA, "sess-b")
	assert.ErrorIs(t, err, ErrImpersonationSessionNotFound)
	got, err := manager.GetImpersonationSession(ctxA, "sess-a")
	require.NoError(t, err)
	assert.Equal(t, "sess-a", got.ID)

	listed, err := manager.ListImpersonations(ctxA, false, 0)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"sess-a"}, sessionIDs(listed))

	active, err := manager.GetActiveImpersonations(ctxA, 7)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"sess-a"}, sessionIDs(active))

	assert.ErrorIs(t, manager.EndImpersonation(ctxA, "sess-b"), ErrImpersonationSessionNotFound)
	sys := tenantctx.WithSystem(context.Background())
	stillActive, err := manager.GetImpersonationSession(sys, "sess-b")
	require.NoError(t, err)
	assert.Nil(t, stillActive.EndedAt, "a tenant-a caller ended tenant-b's session")
}

// The platform sees every tenant's sessions; an unbound caller sees none.
func TestAdminManager_ImpersonationSystemAndUnbound(t *testing.T) {
	manager := newImpersonationTenantFixture(t)
	sys := tenantctx.WithSystem(context.Background())

	listed, err := manager.ListImpersonations(sys, false, 0)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"sess-a", "sess-b"}, sessionIDs(listed))

	unbound := context.Background()
	_, err = manager.ListImpersonations(unbound, false, 0)
	assert.Error(t, err)
	_, err = manager.GetImpersonationSession(unbound, "sess-a")
	assert.Error(t, err)
	_, err = manager.GetActiveImpersonations(unbound, 7)
	assert.Error(t, err)
	assert.Error(t, manager.EndImpersonation(unbound, "sess-a"))
}

// A caller cannot count operations or write audit records against another
// tenant's impersonation session (#2745); an unbound caller is refused.
func TestAdminManager_RecordImpersonatedOperationConfinedToTenant(t *testing.T) {
	manager := newImpersonationTenantFixture(t)
	ctxA := tenantctx.WithTenant(context.Background(), "tenant-a")
	sys := tenantctx.WithSystem(context.Background())

	err := manager.RecordImpersonatedOperation(ctxA, "sess-b", "document.read", nil, AuditOutcomeSuccess, nil)
	assert.ErrorIs(t, err, ErrImpersonationSessionNotFound)
	b, err := manager.GetImpersonationSession(sys, "sess-b")
	require.NoError(t, err)
	assert.Zero(t, b.OperationCount, "a tenant-a caller counted an operation on tenant-b's session")

	require.NoError(t, manager.RecordImpersonatedOperation(ctxA, "sess-a", "document.read", nil, AuditOutcomeSuccess, nil))
	a, err := manager.GetImpersonationSession(sys, "sess-a")
	require.NoError(t, err)
	assert.EqualValues(t, 1, a.OperationCount)

	assert.Error(t, manager.RecordImpersonatedOperation(context.Background(), "sess-a", "document.read", nil, AuditOutcomeSuccess, nil))
}
