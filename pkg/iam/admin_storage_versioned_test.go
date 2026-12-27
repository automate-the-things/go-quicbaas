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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// casMockKVStore is swapMockKVStore with the store's guarded delete.
type casMockKVStore struct{ swapMockKVStore }

// CompareAndDelete deletes key only while it holds expected.
func (s casMockKVStore) CompareAndDelete(_ context.Context, key string, expected []byte) (bool, error) {
	value, ok := s.data[key]
	if !ok || !bytes.Equal(value, expected) {
		return false, nil
	}
	delete(s.data, key)
	return true, nil
}

// assignmentReadErrorKV fails every Get with err.
type assignmentReadErrorKV struct {
	interfaces.KVStore
	err error
}

func (s assignmentReadErrorKV) Get(context.Context, string) ([]byte, error) { return nil, s.err }

// Both storages commit a conditional write only over the version it was
// decided on.
func TestVersionedAdminStorage_Contract(t *testing.T) {
	type versionedStorage interface {
		AdminStorage
		VersionedAdminStorage
	}
	ctx := context.Background()
	for name, newStorage := range map[string]func() versionedStorage{
		"memory": func() versionedStorage { return NewMemoryAdminStorage() },
		"backend": func() versionedStorage {
			return NewBackendAdminStorage(casMockKVStore{swapMockKVStore{newMockKVStore().(*mockKVStore)}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Run("version read", func(t *testing.T) {
				storage := newStorage()
				_, _, err := storage.GetAssignmentVersion(ctx, "")
				require.Error(t, err)
				assert.Equal(t, dberrors.ErrInvalidInput, dberrors.Code(err), "got %v", err)
				_, _, err = storage.GetAssignmentVersion(ctx, "unknown")
				require.Error(t, err)
				assert.True(t, dberrors.IsNotFound(err), "got %v", err)
			})

			t.Run("swap", func(t *testing.T) {
				storage := newStorage()
				for _, invalid := range []*AdminAssignment{nil, {}} {
					_, ok, err := storage.SwapAssignment(ctx, invalid, nil)
					require.Error(t, err)
					assert.False(t, ok)
					assert.Equal(t, dberrors.ErrInvalidInput, dberrors.Code(err), "got %v", err)
				}

				storeGrant(t, storage, "grant", "tenant-1")
				a, first, err := storage.GetAssignmentVersion(ctx, "grant")
				require.NoError(t, err)

				gone := *a
				gone.ID = "gone"
				_, ok, err := storage.SwapAssignment(ctx, &gone, first)
				require.NoError(t, err)
				assert.False(t, ok, "a record that is gone must not be written")
				_, err = storage.GetAssignment(ctx, "gone")
				assert.True(t, dberrors.IsNotFound(err), "got %v", err)

				a.Active = false
				second, ok, err := storage.SwapAssignment(ctx, a, first)
				require.NoError(t, err)
				require.True(t, ok)

				stale := *a
				stale.Active = true
				_, ok, err = storage.SwapAssignment(ctx, &stale, first)
				require.NoError(t, err)
				assert.False(t, ok, "a stale version must not be written")
				assert.False(t, storedGrant(t, storage, "grant").Active)

				a.GrantedBy = "next"
				_, ok, err = storage.SwapAssignment(ctx, a, second)
				require.NoError(t, err)
				assert.True(t, ok, "the version a swap returns is the current one")
				assert.Equal(t, "next", storedGrant(t, storage, "grant").GrantedBy)
			})

			t.Run("delete", func(t *testing.T) {
				storage := newStorage()
				storeGrant(t, storage, "grant", "tenant-1")
				a, stale, err := storage.GetAssignmentVersion(ctx, "grant")
				require.NoError(t, err)
				a.Active = false
				current, ok, err := storage.SwapAssignment(ctx, a, stale)
				require.NoError(t, err)
				require.True(t, ok)

				deleted, err := storage.DeleteAssignmentVersion(ctx, "grant", stale)
				require.NoError(t, err)
				assert.False(t, deleted)
				assert.False(t, storedGrant(t, storage, "grant").Active)

				deleted, err = storage.DeleteAssignmentVersion(ctx, "grant", current)
				require.NoError(t, err)
				assert.True(t, deleted)
				_, err = storage.GetAssignment(ctx, "grant")
				assert.True(t, dberrors.IsNotFound(err), "got %v", err)

				deleted, err = storage.DeleteAssignmentVersion(ctx, "grant", current)
				require.NoError(t, err)
				assert.False(t, deleted)
			})
		})
	}
}

// createMockKVStore is casMockKVStore with the store's create-only write,
// which answers err when it is set.
type createMockKVStore struct {
	casMockKVStore
	err error
}

func (s createMockKVStore) PutIfAbsent(_ context.Context, key string, value []byte) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	if _, ok := s.data[key]; ok {
		return false, nil
	}
	s.data[key] = append([]byte(nil), value...)
	return true, nil
}

// A create goes through the KV store's create-only write where it has one:
// a duplicate is refused, and a refusal of that write stores nothing.
func TestBackendAdminStorage_CreateOnlyWrite(t *testing.T) {
	ctx := context.Background()
	kv := createMockKVStore{casMockKVStore: casMockKVStore{swapMockKVStore{newMockKVStore().(*mockKVStore)}}}
	storage := NewBackendAdminStorage(kv)
	storeGrant(t, storage, "grant", "tenant-1")
	err := storage.CreateAssignment(ctx, &AdminAssignment{ID: "grant", UserID: 60002})
	require.Error(t, err)
	assert.Equal(t, dberrors.ErrAlreadyExists, dberrors.Code(err), "got %v", err)
	assert.Equal(t, uint64(60001), storedGrant(t, storage, "grant").UserID)

	kv.err = errStoreDown
	storage = NewBackendAdminStorage(kv)
	require.ErrorIs(t, storage.CreateAssignment(ctx, &AdminAssignment{ID: "other", UserID: 60002}), errStoreDown)
	_, err = storage.GetAssignment(ctx, "other")
	assert.True(t, dberrors.IsNotFound(err), "got %v", err)
}

func TestBackendAdminStorage_VersionedFaults(t *testing.T) {
	ctx := context.Background()

	t.Run("record is not JSON", func(t *testing.T) {
		kv := newMockKVStore()
		require.NoError(t, kv.Put(ctx, adminAssignmentKey("grant"), []byte("not json")))
		_, _, err := NewBackendAdminStorage(kv).GetAssignmentVersion(ctx, "grant")
		require.Error(t, err)
		assert.Equal(t, dberrors.ErrInternal, dberrors.Code(err), "got %v", err)
	})

	t.Run("read fails", func(t *testing.T) {
		storage := NewBackendAdminStorage(assignmentReadErrorKV{KVStore: newMockKVStore(), err: errStoreDown})
		_, _, err := storage.GetAssignmentVersion(ctx, "grant")
		require.ErrorIs(t, err, errStoreDown)
		assert.False(t, dberrors.IsNotFound(err))
	})

	t.Run("no conditional operations", func(t *testing.T) {
		// The interface alone: the mock itself has a guarded delete.
		storage := NewBackendAdminStorage(struct{ interfaces.KVStore }{newMockKVStore()})
		storeGrant(t, storage, "grant", "tenant-1")
		a, version, err := storage.GetAssignmentVersion(ctx, "grant")
		require.NoError(t, err)
		before := storedGrant(t, storage, "grant")

		a.Active = false
		_, ok, err := storage.SwapAssignment(ctx, a, version)
		require.Error(t, err)
		assert.False(t, ok)
		assert.Equal(t, dberrors.ErrInternal, dberrors.Code(err), "got %v", err)

		ok, err = storage.DeleteAssignmentVersion(ctx, "grant", version)
		require.Error(t, err)
		assert.False(t, ok)
		assert.Equal(t, dberrors.ErrInternal, dberrors.Code(err), "got %v", err)
		assert.Equal(t, before, storedGrant(t, storage, "grant"))
	})
}
