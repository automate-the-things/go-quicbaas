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
	"bytes"
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// hookTargetResolver answers GetUser with the user asked for, of the tenant
// asked for, after running onLookup once: the hook runs between an update's
// authorization and its write.
type hookTargetResolver struct {
	onLookup func()
}

func (r *hookTargetResolver) GetUser(_ context.Context, tenantID string, userID uint64) (*User, error) {
	if hook := r.onLookup; hook != nil {
		r.onLookup = nil
		hook()
	}
	return &User{ID: userID, TenantID: tenantID}, nil
}

// otherUserResolver answers every lookup with user 50009 of the tenant asked
// for, whichever user was asked for.
type otherUserResolver struct{}

func (otherUserResolver) GetUser(_ context.Context, tenantID string, _ uint64) (*User, error) {
	return &User{ID: 50009, TenantID: tenantID}, nil
}

// swapMockKVStore is the test mockKVStore with the store's guarded swap, so a BackendAdminStorage over it commits an assignment update conditionally.
type swapMockKVStore struct{ *mockKVStore }

// CompareAndSwap replaces key's value with next only while it holds expected.
func (s swapMockKVStore) CompareAndSwap(_ context.Context, key string, expected, next []byte) (bool, error) {
	value, ok := s.data[key]
	if !ok || !bytes.Equal(value, expected) {
		return false, nil
	}
	s.data[key] = append([]byte(nil), next...)
	return true, nil
}

// A grant goes only to the user named: a lookup that answers with another
// user of the caller's tenant is refused, on create and on update.
func TestAssignmentForCaller_GranteeIsTheNamedUser(t *testing.T) {
	m, err := NewAdminManager(AdminManagerOptions{
		AdminStorage:         NewMemoryAdminStorage(),
		ImpersonationStorage: NewMemoryImpersonationStorage(),
		AuditLogger:          NewNodeAuditLogger(qrdbsdk.NewAuditRingBuffer(1000)),
		TargetResolver:       otherUserResolver{},
	})
	require.NoError(t, err)
	sys := tenantctx.WithSystem(context.Background())
	ctx := tenantCtx("tenant-1")

	_, err = m.CreateAssignmentForCaller(ctx, CreateAdminAssignmentOptions{
		UserID: 50001, AdminRole: AdminRoleUserAdmin, TenantIDs: []string{"tenant-1"}, GrantedBy: "t1",
	})
	require.Error(t, err)
	assert.Equal(t, dberrors.ErrNotFound, dberrors.Code(err), "want ErrNotFound, got %v", err)
	stored, err := m.ListAssignments(sys, ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	assert.Empty(t, stored, "a refused create must store nothing")

	a := seedAssignment(t, m, 50001, []string{"tenant-1"})
	_, err = m.UpdateAssignmentForCaller(ctx, a.ID, UpdateAdminAssignmentOptions{
		Permissions: []AdminPermission{PermUserRead},
	})
	require.Error(t, err)
	assert.Equal(t, dberrors.ErrNotFound, dberrors.Code(err), "want ErrNotFound, got %v", err)
	after, err := m.GetAssignment(sys, a.ID)
	require.NoError(t, err)
	assert.Empty(t, after.Permissions, "a refused update must change nothing")
}

// An update commits only against the assignment version its authorization
// was decided on: a record another writer changes between the check and
// the write is read and checked again, never overwritten unchecked.
func TestUpdateAssignmentForCaller_CommitsOnlyTheCheckedVersion(t *testing.T) {
	storages := map[string]func() AdminStorage{
		"memory":  func() AdminStorage { return NewMemoryAdminStorage() },
		"backend": func() AdminStorage { return NewBackendAdminStorage(swapMockKVStore{newMockKVStore().(*mockKVStore)}) },
	}
	for name, newStorage := range storages {
		t.Run(name, func(t *testing.T) {
			sys := tenantctx.WithSystem(context.Background())
			ctx := tenantCtx("tenant-1")
			setup := func(t *testing.T) (*AdminManager, AdminStorage, *hookTargetResolver, *AdminAssignment) {
				storage := newStorage()
				resolver := &hookTargetResolver{}
				m, err := NewAdminManager(AdminManagerOptions{
					AdminStorage:         storage,
					ImpersonationStorage: NewMemoryImpersonationStorage(),
					AuditLogger:          NewNodeAuditLogger(qrdbsdk.NewAuditRingBuffer(1000)),
					TargetResolver:       resolver,
				})
				require.NoError(t, err)
				a := seedAssignment(t, m, 50001, []string{"tenant-1"})
				return m, storage, resolver, a
			}

			t.Run("moved out of reach", func(t *testing.T) {
				m, storage, resolver, a := setup(t)
				resolver.onLookup = func() {
					moved, err := storage.GetAssignment(sys, a.ID)
					require.NoError(t, err)
					moved.TenantIDs = []string{"tenant-2"}
					require.NoError(t, storage.UpdateAssignment(sys, moved))
				}
				_, err := m.UpdateAssignmentForCaller(ctx, a.ID, UpdateAdminAssignmentOptions{
					Permissions: []AdminPermission{PermUserRead},
				})
				assert.ErrorIs(t, err, ErrAdminAssignmentNotFound)
				after, err := m.GetAssignment(sys, a.ID)
				require.NoError(t, err)
				assert.Equal(t, []string{"tenant-2"}, after.TenantIDs, "the other writer's change must stand")
				assert.Empty(t, after.Permissions, "a refused update must change nothing")
			})

			t.Run("changed within reach", func(t *testing.T) {
				m, storage, resolver, a := setup(t)
				resolver.onLookup = func() {
					changed, err := storage.GetAssignment(sys, a.ID)
					require.NoError(t, err)
					changed.Metadata = map[string]string{"other": "writer"}
					require.NoError(t, storage.UpdateAssignment(sys, changed))
				}
				_, err := m.UpdateAssignmentForCaller(ctx, a.ID, UpdateAdminAssignmentOptions{
					Permissions: []AdminPermission{PermUserRead},
				})
				require.NoError(t, err)
				after, err := m.GetAssignment(sys, a.ID)
				require.NoError(t, err)
				assert.Equal(t, []AdminPermission{PermUserRead}, after.Permissions)
				assert.Equal(t, "writer", after.Metadata["other"], "the update must apply over the version it re-checked")
			})
		})
	}
}
