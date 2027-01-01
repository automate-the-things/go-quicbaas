//go:build !integration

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

package service

import (
	"context"
	stderrors "errors"
	"strings"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

const protectedKeyName = "protected-key"

// putErrorKVStore fails every write.
type putErrorKVStore struct {
	*mockKVStoreForKMS
}

func (s *putErrorKVStore) Put(_ context.Context, _ string, _ []byte) error {
	return stderrors.New("raft: no leader")
}

func newProtectionStore() *mockKVStoreForKMS {
	return &mockKVStoreForKMS{data: map[string][]byte{}}
}

// protectionRecords lists the deletion protection records in store.
func protectionRecords(store *mockKVStoreForKMS) []string {
	var found []string
	for key := range store.data {
		if strings.HasPrefix(key, "kms:delprotect:") {
			found = append(found, key)
		}
	}
	return found
}

// protectionCreate is one way to create a key, with or without protection.
type protectionCreate struct {
	name   string
	create func(svc *kmsServiceImpl, protected bool) error
}

func protectionCreates() []protectionCreate {
	return []protectionCreate{
		{"generate", func(svc *kmsServiceImpl, protected bool) error {
			_, err := svc.GenerateKey(systemTenantCtx(), &GenerateKeyRequest{
				Name:               protectedKeyName,
				KeyAttributes:      &xkmssdk.KeyAttributes{SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM},
				Usage:              []KeyUsage{KeyUsageEncrypt, KeyUsageDecrypt},
				DeletionProtection: protected,
			})
			return err
		}},
		{"import", func(svc *kmsServiceImpl, protected bool) error {
			_, err := svc.ImportKey(systemTenantCtx(), &ImportKeyRequest{
				Name:               protectedKeyName,
				KeyMaterial:        []byte("mock-encrypted-key-material"),
				WrappingKeyID:      "wrapping-key-1",
				KeyAttributes:      &xkmssdk.KeyAttributes{SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM},
				Usage:              []KeyUsage{KeyUsageEncrypt, KeyUsageDecrypt},
				DeletionProtection: protected,
			})
			return err
		}},
	}
}

// countDeletes makes mgr count the deletes that reach it.
func countDeletes(mgr *mockKMSManager) *int {
	calls := 0
	mgr.deleteKeyFn = func(_ context.Context, keyID string) error {
		calls++
		delete(mgr.keys, keyID)
		return nil
	}
	return &calls
}

func TestKMSService_DeleteKey_RefusesProtectedKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		meta interface{}
	}{
		{"kms metadata", &kms.KeyMetadata{KeyID: protectedKeyName, Version: 1, DeletionProtection: true}},
		{"service metadata", &KeyMetadata{KeyID: protectedKeyName, Version: 1, DeletionProtection: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := newMockKMSManager()
			mgr.getKeyFn = func(context.Context, string) (interface{}, error) { return tc.meta, nil }
			deletes := countDeletes(mgr)
			svc := newKMSService(mgr, newMockLogger())

			resp, err := svc.DeleteKey(systemTenantCtx(), &DeleteKeyRequest{KeyID: protectedKeyName})
			require.Error(t, err)
			require.Nil(t, resp)
			require.Equal(t, errors.ErrPreconditionFailed, errors.Code(err))
			require.Zero(t, *deletes, "a refused delete must not reach the manager")

			_, err = svc.DeleteKey(systemTenantCtx(), &DeleteKeyRequest{KeyID: protectedKeyName, Force: true})
			require.NoError(t, err)
			require.Equal(t, 1, *deletes)
		})
	}
}

// The manager's metadata is rebuilt without the flag after a restart, so the
// stored record alone must keep the key.
func TestKMSService_DeleteKey_ProtectionSurvivesRestart(t *testing.T) {
	for _, tc := range protectionCreates() {
		t.Run(tc.name, func(t *testing.T) {
			mgr := newMockKMSManager()
			store := newProtectionStore()
			first := newKMSService(mgr, newMockLogger())
			first.SetKVStore(store)
			require.NoError(t, tc.create(first, true))

			// The double's default metadata never carries the flag.
			second := newKMSService(mgr, newMockLogger())
			second.SetKVStore(store)

			_, err := second.DeleteKey(systemTenantCtx(), &DeleteKeyRequest{KeyID: protectedKeyName})
			require.Error(t, err)
			require.Equal(t, errors.ErrPreconditionFailed, errors.Code(err))
			require.Contains(t, mgr.keys, protectedKeyName)

			_, err = second.DeleteKey(systemTenantCtx(), &DeleteKeyRequest{KeyID: protectedKeyName, Force: true})
			require.NoError(t, err)
			require.NotContains(t, mgr.keys, protectedKeyName)
			require.Empty(t, protectionRecords(store), "a deleted key must leave no protection record")
		})
	}
}

func TestKMSService_DeleteKey_UnprotectedKey(t *testing.T) {
	for _, tc := range protectionCreates() {
		t.Run(tc.name, func(t *testing.T) {
			mgr := newMockKMSManager()
			store := newProtectionStore()
			svc := newKMSService(mgr, newMockLogger())
			svc.SetKVStore(store)
			require.NoError(t, tc.create(svc, false))
			require.Empty(t, protectionRecords(store))

			_, err := svc.DeleteKey(systemTenantCtx(), &DeleteKeyRequest{KeyID: protectedKeyName})
			require.NoError(t, err)
			require.NotContains(t, mgr.keys, protectedKeyName)
		})
	}
}

// A protection check that cannot be answered refuses the delete.
func TestKMSService_DeleteKey_ProtectionReadErrorRefuses(t *testing.T) {
	t.Run("record read fails", func(t *testing.T) {
		mgr := newMockKMSManager()
		mgr.keys[protectedKeyName] = &mockKeyData{keyID: protectedKeyName, version: 1, status: "enabled"}
		deletes := countDeletes(mgr)
		svc := newKMSService(mgr, newMockLogger())
		svc.SetKVStore(&readErrorKVStore{mockKVStoreForKMS: newProtectionStore()})

		resp, err := svc.DeleteKey(systemTenantCtx(), &DeleteKeyRequest{KeyID: protectedKeyName})
		require.Error(t, err)
		require.Nil(t, resp)
		require.Equal(t, errors.ErrStorage, errors.Code(err))
		require.Zero(t, *deletes)
	})

	t.Run("metadata read fails", func(t *testing.T) {
		mgr := newMockKMSManager()
		mgr.getKeyFn = func(context.Context, string) (interface{}, error) {
			return nil, stderrors.New("backend unreachable")
		}
		deletes := countDeletes(mgr)
		svc := newKMSService(mgr, newMockLogger())
		svc.SetKVStore(newProtectionStore())

		resp, err := svc.DeleteKey(systemTenantCtx(), &DeleteKeyRequest{KeyID: protectedKeyName})
		require.Error(t, err)
		require.Nil(t, resp)
		require.Equal(t, errors.ErrInternal, errors.Code(err))
		require.Zero(t, *deletes)
	})
}

// A key whose protection could not be stored must not exist.
func TestKMSService_CreateFailsWhenProtectionIsNotStored(t *testing.T) {
	for _, tc := range protectionCreates() {
		t.Run(tc.name, func(t *testing.T) {
			mgr := newMockKMSManager()
			svc := newKMSService(mgr, newMockLogger())
			svc.SetKVStore(&putErrorKVStore{mockKVStoreForKMS: newProtectionStore()})

			err := tc.create(svc, true)
			require.Error(t, err)
			require.Equal(t, errors.ErrStorage, errors.Code(err))
			require.NotContains(t, mgr.keys, protectedKeyName)
		})

		t.Run(tc.name+" reports a failed cleanup", func(t *testing.T) {
			cleanupErr := stderrors.New("key delete down")
			mgr := newMockKMSManager()
			mgr.deleteKeyFn = func(context.Context, string) error { return cleanupErr }
			svc := newKMSService(mgr, newMockLogger())
			svc.SetKVStore(&putErrorKVStore{mockKVStoreForKMS: newProtectionStore()})

			err := tc.create(svc, true)
			require.Equal(t, errors.ErrStorage, errors.Code(err))
			require.ErrorIs(t, err, cleanupErr)
		})
	}
}

// A create rolled back after the record was written takes the record with it,
// so a retry of the name does not inherit protection.
func TestKMSService_GenerateKey_MetadataStoreFailureRemovesProtection(t *testing.T) {
	mgr := newMetadataStoreKMSManager()
	mgr.storeErr = errMetadataStoreDown
	store := newProtectionStore()
	svc := newKMSService(mgr, newMockLogger())
	svc.SetKVStore(store)

	req := newMetadataGenerateRequest(protectedKeyName)
	req.DeletionProtection = true
	_, err := svc.GenerateKey(systemTenantCtx(), req)
	require.ErrorIs(t, err, errMetadataStoreDown)
	require.NotContains(t, mgr.live, protectedKeyName)
	require.Empty(t, protectionRecords(store))
}
