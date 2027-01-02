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

package service

import (
	"bytes"
	"context"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

const guardedRecordKey = "kms:delprotect:guarded"

// guardedKVStoreForKMS is a mockKVStoreForKMS with the compare calls the
// server's store has.
type guardedKVStoreForKMS struct {
	*mockKVStoreForKMS
}

func newGuardedKVStoreForKMS() *guardedKVStoreForKMS {
	return &guardedKVStoreForKMS{mockKVStoreForKMS: &mockKVStoreForKMS{data: map[string][]byte{}}}
}

func (s *guardedKVStoreForKMS) PutIfAbsent(_ context.Context, key string, value []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data[key]; ok {
		return false, nil
	}
	s.data[key] = bytes.Clone(value)
	return true, nil
}

func (s *guardedKVStoreForKMS) CompareAndSwap(_ context.Context, key string, expected, next []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if current, ok := s.data[key]; !ok || !bytes.Equal(current, expected) {
		return false, nil
	}
	s.data[key] = bytes.Clone(next)
	return true, nil
}

func (s *guardedKVStoreForKMS) CompareAndDelete(_ context.Context, key string, expected []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if current, ok := s.data[key]; !ok || !bytes.Equal(current, expected) {
		return false, nil
	}
	delete(s.data, key)
	return true, nil
}

// protectionStores are the stores the service runs with: the server's, one
// without the compare calls, and none (embedded use).
func protectionStores() map[string]func() interfaces.KVStore {
	return map[string]func() interfaces.KVStore{
		"guarded store": func() interfaces.KVStore { return newGuardedKVStoreForKMS() },
		"plain store":   func() interfaces.KVStore { return &mockKVStoreForKMS{data: map[string][]byte{}} },
		"no store":      func() interfaces.KVStore { return nil },
	}
}

func newProtectionService(mgr interfaces.KMSManager, store interfaces.KVStore) *kmsServiceImpl {
	svc := newKMSService(mgr, newMockLogger())
	if store != nil {
		svc.SetKVStore(store)
	}
	return svc
}

// protectionCreators create the key "guarded" on every path that makes one.
func protectionCreators(protected bool) map[string]func(*kmsServiceImpl) error {
	return map[string]func(*kmsServiceImpl) error{
		"generate": func(svc *kmsServiceImpl) error {
			req := newMetadataGenerateRequest("guarded")
			req.DeletionProtection = protected
			_, err := svc.GenerateKey(systemTenantCtx(), req)
			return err
		},
		"import": func(svc *kmsServiceImpl) error {
			req := newProtectedImportRequest("guarded")
			req.DeletionProtection = protected
			_, err := svc.ImportKey(systemTenantCtx(), req)
			return err
		},
	}
}

// recordUnprotected gives a key a test put into the manager the record it would
// have if the service had made it without deletion protection.
func recordUnprotected(t *testing.T, svc *kmsServiceImpl, scopedKeyID string) {
	t.Helper()
	claim, err := svc.protectionRecords().Claim(context.Background(), svc.kmsManager, scopedKeyID, false, "test")
	require.NoError(t, err)
	require.NoError(t, claim.Settle(context.Background()))
}

func deleteGuarded(svc *kmsServiceImpl, force bool) error {
	_, err := svc.DeleteKey(systemTenantCtx(), &DeleteKeyRequest{KeyID: "guarded", Force: force})
	return err
}

// requireReportedProtection reads the flag through every call that reports it.
func requireReportedProtection(t *testing.T, svc *kmsServiceImpl, want bool) {
	t.Helper()
	ctx := systemTenantCtx()
	key, err := svc.GetKey(ctx, &GetKeyRequest{KeyID: "guarded"})
	require.NoError(t, err)
	assert.Equal(t, want, key.Metadata.DeletionProtection, "GetKey")
	meta, err := svc.GetKeyMetadata(ctx, &GetKeyMetadataRequest{KeyID: "guarded"})
	require.NoError(t, err)
	assert.Equal(t, want, meta.Metadata.DeletionProtection, "GetKeyMetadata")
	description := "updated"
	updated, err := svc.UpdateKeyMetadata(ctx, &UpdateKeyMetadataRequest{KeyID: "guarded", Description: &description})
	require.NoError(t, err)
	assert.Equal(t, want, updated.Metadata.DeletionProtection, "UpdateKeyMetadata")
}

// restartManager drops the manager's in-memory metadata, as a restart does:
// the backend knows the key, not its protection.
func restartManager(mgr *metadataStoreKMSManager) {
	mgr.live["guarded"] = &kms.KeyMetadata{KeyID: "guarded", Version: 1}
}

// A key an earlier release made has no record: an ordinary delete is refused,
// the reads say so, and force deletes it.
func TestKMSService_DeleteKey_KeyWithoutRecordNeedsForce(t *testing.T) {
	for name, newStore := range protectionStores() {
		t.Run(name, func(t *testing.T) {
			mgr := newMetadataStoreKMSManager()
			restartManager(mgr)
			svc := newProtectionService(mgr, newStore())

			err := deleteGuarded(svc, false)
			requireKMSErrorCode(t, err, errors.ErrForbidden)
			assert.ErrorContains(t, err, "not known")
			assert.ErrorContains(t, err, "force")
			assert.Contains(t, mgr.live, "guarded")
			requireReportedProtection(t, svc, true)

			require.NoError(t, deleteGuarded(svc, true))
			assert.Empty(t, mgr.live)
		})
	}
}

// Deletion protection has no exception: force does not override it.
func TestKMSService_DeleteKey_ForceRefusedForProtectedKey(t *testing.T) {
	for storeName, newStore := range protectionStores() {
		for createName, create := range protectionCreators(true) {
			t.Run(storeName+" "+createName, func(t *testing.T) {
				mgr := withImport(newMetadataStoreKMSManager())
				svc := newProtectionService(mgr, newStore())
				require.NoError(t, create(svc))

				for _, force := range []bool{false, true} {
					requireKMSErrorCode(t, deleteGuarded(svc, force), errors.ErrForbidden)
					require.Contains(t, mgr.live, "guarded", "force=%v", force)
				}
				requireReportedProtection(t, svc, true)
			})
		}
	}
}

// After a restart the read and the delete answer from the stored record.
func TestKMSService_DeleteProtection_AfterRestart(t *testing.T) {
	for _, protected := range []bool{true, false} {
		for name, create := range protectionCreators(protected) {
			t.Run(name, func(t *testing.T) {
				mgr := withImport(newMetadataStoreKMSManager())
				store := newGuardedKVStoreForKMS()
				require.NoError(t, create(newProtectionService(mgr, store)))

				restartManager(mgr)
				restarted := newProtectionService(mgr, store)
				requireReportedProtection(t, restarted, protected)
				if !protected {
					require.NoError(t, deleteGuarded(restarted, false))
					assert.Empty(t, mgr.live)
					assert.Empty(t, store.data, "the record outlived its key")
					return
				}
				for _, force := range []bool{false, true} {
					requireKMSErrorCode(t, deleteGuarded(restarted, force), errors.ErrForbidden)
					require.Contains(t, mgr.live, "guarded", "force=%v", force)
				}
			})
		}
	}
}

// Embedded use has no store: the state lives as long as the process, and a key
// from before the process is one whose state is not known.
func TestKMSService_DeleteProtection_NoStoreForgetsAtRestart(t *testing.T) {
	mgr := withImport(newMetadataStoreKMSManager())
	svc := newProtectionService(mgr, nil)
	require.NoError(t, protectionCreators(false)["generate"](svc))
	requireReportedProtection(t, svc, false)

	restartManager(mgr)
	restarted := newProtectionService(mgr, nil)
	requireKMSErrorCode(t, deleteGuarded(restarted, false), errors.ErrForbidden)
	requireReportedProtection(t, restarted, true)

	require.NoError(t, deleteGuarded(svc, false), "the process that made the key knows its state")
	assert.Empty(t, mgr.live)
}

// The record exists before the manager makes the key, so no delete ever sees
// the key without one.
func TestKMSService_CreateKey_RecordPrecedesKey(t *testing.T) {
	for _, protected := range []bool{true, false} {
		for name, create := range protectionCreators(protected) {
			t.Run(name, func(t *testing.T) {
				mgr := withImport(newMetadataStoreKMSManager())
				store := newGuardedKVStoreForKMS()
				asked := false
				generate, imported := mgr.generateKeyFn, mgr.importKeyFn
				mgr.generateKeyFn = func(ctx context.Context, attrs *xkmssdk.KeyAttributes) (interface{}, error) {
					asked = true
					assert.Contains(t, store.data, guardedRecordKey, "the key is made before its record")
					return generate(ctx, attrs)
				}
				mgr.importKeyFn = func(ctx context.Context, keyID string, material []byte, algorithm string) (interface{}, error) {
					asked = true
					assert.Contains(t, store.data, guardedRecordKey, "the key is made before its record")
					return imported(ctx, keyID, material, algorithm)
				}
				require.NoError(t, create(newProtectionService(mgr, store)))
				assert.True(t, asked)
			})
		}
	}
}

// Creating a name that is taken changes nothing about the key that has it.
func TestKMSService_CreateKey_KeepsRecordOfExistingKey(t *testing.T) {
	for name, create := range protectionCreators(false) {
		t.Run(name, func(t *testing.T) {
			mgr := withImport(newMetadataStoreKMSManager())
			store := newGuardedKVStoreForKMS()
			require.NoError(t, protectionCreators(true)["generate"](newProtectionService(mgr, store)))
			before := bytes.Clone(store.data[guardedRecordKey])

			other := newProtectionService(mgr, store)
			requireKMSErrorCode(t, create(other), errors.ErrAlreadyExists)
			assert.Equal(t, before, store.data[guardedRecordKey])
			restartManager(mgr)
			requireKMSErrorCode(t, deleteGuarded(other, false), errors.ErrForbidden)
			assert.Contains(t, mgr.live, "guarded")
		})
	}
}

// Every key has a record of its own, and a record left behind by a key that is
// gone does not speak for the next key of the name.
func TestKMSService_CreateKey_ReplacesLeftoverRecord(t *testing.T) {
	for name, create := range protectionCreators(false) {
		t.Run(name, func(t *testing.T) {
			mgr := withImport(newMetadataStoreKMSManager())
			mgr.getKeyFn = notFoundGetKey(mgr)
			store := newGuardedKVStoreForKMS()
			require.NoError(t, protectionCreators(true)["generate"](newProtectionService(mgr, store)))
			leftover := bytes.Clone(store.data[guardedRecordKey])
			delete(mgr.live, "guarded")

			svc := newProtectionService(mgr, store)
			require.NoError(t, create(svc))
			assert.NotEqual(t, leftover, store.data[guardedRecordKey])
			requireReportedProtection(t, svc, false)
			first := bytes.Clone(store.data[guardedRecordKey])

			require.NoError(t, deleteGuarded(svc, false))
			require.NoError(t, create(svc))
			assert.NotEqual(t, first, store.data[guardedRecordKey], "two keys share one record")
		})
	}
}

// notFoundGetKey answers a missing key as the real manager does.
func notFoundGetKey(mgr *metadataStoreKMSManager) func(context.Context, string) (interface{}, error) {
	return func(_ context.Context, keyID string) (interface{}, error) {
		if meta, ok := mgr.live[keyID]; ok {
			return meta, nil
		}
		return nil, errors.Wrap(kms.ErrKeyNotFound, errors.ErrNotFound, "kms.GetKey")
	}
}

// The cleanup after a delete removes the record of the deleted key only.
func TestKMSService_DeleteKey_KeepsRecordOfNewKeySameName(t *testing.T) {
	mgr := newMetadataStoreKMSManager()
	store := newGuardedKVStoreForKMS()
	svc := newProtectionService(mgr, store)
	require.NoError(t, protectionCreators(false)["generate"](svc))

	// Another node makes a protected key of the name right after the delete.
	otherStore := newGuardedKVStoreForKMS()
	require.NoError(t, protectionCreators(true)["generate"](newProtectionService(newMetadataStoreKMSManager(), otherStore)))
	newRecord := otherStore.data[guardedRecordKey]
	remove := mgr.deleteKeyFn
	mgr.deleteKeyFn = func(ctx context.Context, keyID string) error {
		if err := remove(ctx, keyID); err != nil {
			return err
		}
		return store.Put(ctx, guardedRecordKey, newRecord)
	}

	require.NoError(t, deleteGuarded(svc, false))
	assert.Equal(t, newRecord, store.data[guardedRecordKey], "the delete removed the record of the new key")
}

// A creation whose record was taken over fails and leaves no key.
func TestKMSService_CreateKey_LostRecordDiscardsKey(t *testing.T) {
	for name, create := range protectionCreators(true) {
		t.Run(name, func(t *testing.T) {
			mgr := withImport(newMetadataStoreKMSManager())
			store := newGuardedKVStoreForKMS()
			generate, imported := mgr.generateKeyFn, mgr.importKeyFn
			mgr.generateKeyFn = func(ctx context.Context, attrs *xkmssdk.KeyAttributes) (interface{}, error) {
				delete(store.data, guardedRecordKey)
				return generate(ctx, attrs)
			}
			mgr.importKeyFn = func(ctx context.Context, keyID string, material []byte, algorithm string) (interface{}, error) {
				delete(store.data, guardedRecordKey)
				return imported(ctx, keyID, material, algorithm)
			}
			requireKMSErrorCode(t, create(newProtectionService(mgr, store)), errors.ErrInternal)
			assert.Empty(t, mgr.live)
		})
	}
}

// A rollback that could not delete the key keeps what the record says.
func TestKMSService_CreateKey_FailedRollbackKeepsRecord(t *testing.T) {
	for name, create := range protectionCreators(true) {
		t.Run(name, func(t *testing.T) {
			mgr := withImport(newMetadataStoreKMSManager())
			mgr.storeErr = errMetadataStoreDown
			mgr.deleteErr = errMetadataDeleteDown
			store := newGuardedKVStoreForKMS()

			err := create(newProtectionService(mgr, store))
			require.ErrorIs(t, err, errMetadataStoreDown)
			require.ErrorIs(t, err, errMetadataDeleteDown)
			require.Contains(t, mgr.live, "guarded")
			require.Contains(t, store.data, guardedRecordKey, "the key is still there, its record is not")

			mgr.storeErr, mgr.deleteErr = nil, nil
			restartManager(mgr)
			restarted := newProtectionService(mgr, store)
			for _, force := range []bool{false, true} {
				requireKMSErrorCode(t, deleteGuarded(restarted, force), errors.ErrForbidden)
				require.Contains(t, mgr.live, "guarded", "force=%v", force)
			}
		})
	}
}

// A creation the manager refuses leaves no record.
func TestKMSService_CreateKey_ManagerFailureLeavesNoRecord(t *testing.T) {
	for name, create := range protectionCreators(true) {
		t.Run(name, func(t *testing.T) {
			mgr := newMetadataStoreKMSManager()
			mgr.generateKeyFn = func(context.Context, *xkmssdk.KeyAttributes) (interface{}, error) {
				return nil, errMetadataStoreDown
			}
			mgr.importKeyFn = func(context.Context, string, []byte, string) (interface{}, error) {
				return nil, errMetadataStoreDown
			}
			store := newGuardedKVStoreForKMS()
			require.ErrorIs(t, create(newProtectionService(mgr, store)), errMetadataStoreDown)
			assert.Empty(t, store.data)
		})
	}
}

// A record that cannot be read is an error on every call, never "false", and
// force does not get past it.
func TestKMSService_DeleteProtection_UnreadableRecord(t *testing.T) {
	stores := map[string]interfaces.KVStore{
		"store down": &readErrorKVStore{mockKVStoreForKMS: &mockKVStoreForKMS{data: map[string][]byte{}}},
	}
	for name, record := range map[string]string{
		"no record":       "\x01",
		"no protection":   `{"id":"a"}`,
		"no identifier":   `{"protected":false}`,
		"wrong type":      `{"id":"a","protected":"no"}`,
		"truncated":       `{"id":"a","prot`,
		"something after": `{"id":"a","protected":false}{"protected":true}`,
	} {
		store := newGuardedKVStoreForKMS()
		store.data[guardedRecordKey] = []byte(record)
		stores[name] = store
	}
	for name, store := range stores {
		t.Run(name, func(t *testing.T) {
			ctx := systemTenantCtx()
			mgr := newMetadataStoreKMSManager()
			restartManager(mgr)
			svc := newProtectionService(mgr, store)

			_, err := svc.GetKey(ctx, &GetKeyRequest{KeyID: "guarded"})
			requireKMSErrorCode(t, err, errors.ErrStorage)
			_, err = svc.GetKeyMetadata(ctx, &GetKeyMetadataRequest{KeyID: "guarded"})
			requireKMSErrorCode(t, err, errors.ErrStorage)
			description := "updated"
			_, err = svc.UpdateKeyMetadata(ctx, &UpdateKeyMetadataRequest{KeyID: "guarded", Description: &description})
			requireKMSErrorCode(t, err, errors.ErrStorage)
			assert.Empty(t, mgr.live["guarded"].Description, "the refused update was applied")
			for _, force := range []bool{false, true} {
				requireKMSErrorCode(t, deleteGuarded(svc, force), errors.ErrStorage)
				require.Contains(t, mgr.live, "guarded", "force=%v", force)
			}
		})
	}
}
