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
	"context"
	stderrors "errors"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/kmsdelete"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

var errProtectionPutDown = stderrors.New("protection put down")

func newProtectedGenerateRequest(name string) *GenerateKeyRequest {
	req := newMetadataGenerateRequest(name)
	req.DeletionProtection = true
	return req
}

func newProtectedImportRequest(name string) *ImportKeyRequest {
	return &ImportKeyRequest{
		Name:               name,
		KeyMaterial:        make([]byte, 32),
		KeyAttributes:      &xkmssdk.KeyAttributes{SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM},
		Usage:              []KeyUsage{KeyUsageEncrypt, KeyUsageDecrypt},
		DeletionProtection: true,
	}
}

// withImport lets the manager import keys into its live map.
func withImport(m *metadataStoreKMSManager) *metadataStoreKMSManager {
	m.importKeyFn = func(_ context.Context, keyID string, _ []byte, algorithm string) (interface{}, error) {
		m.live[keyID] = &kms.KeyMetadata{KeyID: keyID, Name: keyID, Algorithm: algorithm, Version: 1}
		return &kms.KeyMetadata{KeyID: keyID, Name: keyID, Algorithm: algorithm, Version: 1}, nil
	}
	return m
}

func requireKMSErrorCode(t *testing.T, err error, code errors.ErrorCode) {
	t.Helper()
	var qbErr *errors.QBError
	require.ErrorAs(t, err, &qbErr)
	assert.Equal(t, code, qbErr.Code)
}

// A refused deletion leaves the key enabled: it still encrypts and decrypts.
func TestKMSService_DeleteKey_ProtectedKeyStaysUsable(t *testing.T) {
	f := newVersionedCryptoFixture(t)
	f.kmsMgr.getKeyFn = func(_ context.Context, keyID string) (interface{}, error) {
		key, ok := f.kmsMgr.keys[keyID]
		if !ok {
			return nil, kms.ErrKeyNotFound
		}
		return &kms.KeyMetadata{
			KeyID: key.keyID, Algorithm: key.algorithm, Version: int(key.version),
			State: kms.KeyState(key.status), DeletionProtection: true,
		}, nil
	}
	ciphertext := f.encrypt(t, "before")

	resp, err := f.kmsSvc.DeleteKey(systemTenantCtx(), &DeleteKeyRequest{KeyID: versionStatusKeyID})
	assert.Nil(t, resp)
	requireKMSErrorCode(t, err, errors.ErrForbidden)

	require.Contains(t, f.kmsMgr.keys, versionStatusKeyID)
	assert.Equal(t, "enabled", f.kmsMgr.keys[versionStatusKeyID].status)
	f.encrypt(t, "after")
	got, err := f.svc.Decrypt(systemTenantCtx(), &DecryptRequest{KeyID: versionStatusKeyID, Ciphertext: ciphertext})
	require.NoError(t, err)
	assert.Equal(t, []byte("before"), got.Plaintext)
}

// A forced delete of a protected key is refused and changes nothing.
func TestKMSService_DeleteKey_ForceKeepsProtectedKey(t *testing.T) {
	mgr := newMetadataStoreKMSManager()
	store := &mockKVStoreForKMS{data: map[string][]byte{}}
	svc := newKMSService(mgr, newMockLogger())
	svc.SetKVStore(store)
	ctx := systemTenantCtx()
	_, err := svc.GenerateKey(ctx, newProtectedGenerateRequest("guarded"))
	require.NoError(t, err)

	resp, err := svc.DeleteKey(ctx, &DeleteKeyRequest{KeyID: "guarded", Force: true})
	assert.Nil(t, resp)
	requireKMSErrorCode(t, err, errors.ErrForbidden)
	assert.Contains(t, mgr.live, "guarded")
	assert.Contains(t, store.data, kmsdelete.RecordKey("guarded"))
}

// The metadata store is per process: after a restart, or on another node, only
// the stored record says that the key is protected.
func TestKMSService_DeleteKey_ProtectionSurvivesLostMetadata(t *testing.T) {
	creators := map[string]func(*kmsServiceImpl, context.Context) error{
		"generated": func(svc *kmsServiceImpl, ctx context.Context) error {
			_, err := svc.GenerateKey(ctx, newProtectedGenerateRequest("guarded"))
			return err
		},
		"imported": func(svc *kmsServiceImpl, ctx context.Context) error {
			_, err := svc.ImportKey(ctx, newProtectedImportRequest("guarded"))
			return err
		},
	}
	for name, create := range creators {
		t.Run(name, func(t *testing.T) {
			mgr := withImport(newMetadataStoreKMSManager())
			store := &mockKVStoreForKMS{data: map[string][]byte{}}
			ctx := systemTenantCtx()
			svc := newKMSService(mgr, newMockLogger())
			svc.SetKVStore(store)
			require.NoError(t, create(svc, ctx))

			mgr.live["guarded"] = &kms.KeyMetadata{KeyID: "guarded", Version: 1}
			restarted := newKMSService(mgr, newMockLogger())
			restarted.SetKVStore(store)

			_, err := restarted.DeleteKey(ctx, &DeleteKeyRequest{KeyID: "guarded"})
			requireKMSErrorCode(t, err, errors.ErrForbidden)
			assert.Contains(t, mgr.live, "guarded")
		})
	}
}

// Without a KVStore the metadata alone carries the protection, so a rotation
// must not lose it.
func TestKMSService_RotateKey_KeepsDeletionProtection(t *testing.T) {
	mgr := newMetadataStoreKMSManager()
	mgr.rotateKeyFn = func(_ context.Context, keyID string) (interface{}, error) {
		mgr.live[keyID] = &kms.KeyMetadata{KeyID: keyID, Version: 2}
		return &kms.KeyMetadata{KeyID: keyID, Version: 2}, nil
	}
	svc := newKMSService(mgr, newMockLogger())
	ctx := systemTenantCtx()
	_, err := svc.GenerateKey(ctx, newProtectedGenerateRequest("guarded"))
	require.NoError(t, err)

	_, err = svc.RotateKey(ctx, &RotateKeyRequest{KeyID: "guarded"})
	require.NoError(t, err)

	_, err = svc.DeleteKey(ctx, &DeleteKeyRequest{KeyID: "guarded"})
	requireKMSErrorCode(t, err, errors.ErrForbidden)
	assert.Contains(t, mgr.live, "guarded")

	mgr.storeErr = errMetadataStoreDown
	_, err = svc.RotateKey(ctx, &RotateKeyRequest{KeyID: "guarded"})
	require.ErrorIs(t, err, errMetadataStoreDown, "a rotation that lost the protection must say so")
}

// Protection that cannot be read refuses the deletion.
func TestKMSService_DeleteKey_ProtectionLookupFailureRefuses(t *testing.T) {
	ctx := systemTenantCtx()

	t.Run("metadata", func(t *testing.T) {
		errDown := stderrors.New("backend down")
		mgr := newMockKMSManager()
		mgr.keys["guarded"] = &mockKeyData{keyID: "guarded", version: 1, status: "enabled"}
		mgr.getKeyFn = func(context.Context, string) (interface{}, error) { return nil, errDown }
		_, err := newKMSService(mgr, newMockLogger()).DeleteKey(ctx, &DeleteKeyRequest{KeyID: "guarded"})
		require.ErrorIs(t, err, errDown)
		assert.Contains(t, mgr.keys, "guarded")
	})

	t.Run("record", func(t *testing.T) {
		mgr := newMockKMSManager()
		mgr.keys["guarded"] = &mockKeyData{keyID: "guarded", version: 1, status: "enabled"}
		svc := newKMSService(mgr, newMockLogger())
		svc.SetKVStore(&readErrorKVStore{mockKVStoreForKMS: &mockKVStoreForKMS{data: map[string][]byte{}}})
		_, err := svc.DeleteKey(ctx, &DeleteKeyRequest{KeyID: "guarded"})
		requireKMSErrorCode(t, err, errors.ErrStorage)
		assert.Contains(t, mgr.keys, "guarded")
	})
}

// One tenant's protection does not cover another tenant's key of the same name.
func TestKMSService_DeleteKey_ProtectionIsPerTenant(t *testing.T) {
	mgr := newMetadataStoreKMSManager()
	svc := newKMSService(mgr, newMockLogger())
	svc.SetKVStore(&mockKVStoreForKMS{data: map[string][]byte{}})
	guarded := tenantctx.WithTenant(context.Background(), "tenant-a")
	open := tenantctx.WithTenant(context.Background(), "tenant-b")
	_, err := svc.GenerateKey(guarded, newProtectedGenerateRequest("shared"))
	require.NoError(t, err)
	_, err = svc.GenerateKey(open, newMetadataGenerateRequest("shared"))
	require.NoError(t, err)

	_, err = svc.DeleteKey(open, &DeleteKeyRequest{KeyID: "shared"})
	require.NoError(t, err)
	_, err = svc.DeleteKey(guarded, &DeleteKeyRequest{KeyID: "shared"})
	requireKMSErrorCode(t, err, errors.ErrForbidden)
	assert.Len(t, mgr.live, 1)
}

// A key asked for with protection does not outlive a failure to store it.
func TestKMSService_CreateProtectedKey_StoreFailureDiscardsKey(t *testing.T) {
	ctx := systemTenantCtx()
	create := map[string]func(*kmsServiceImpl) error{
		"generate": func(svc *kmsServiceImpl) error {
			_, err := svc.GenerateKey(ctx, newProtectedGenerateRequest("guarded"))
			return err
		},
		"import": func(svc *kmsServiceImpl) error {
			_, err := svc.ImportKey(ctx, newProtectedImportRequest("guarded"))
			return err
		},
	}
	for name, run := range create {
		t.Run(name+" record", func(t *testing.T) {
			mgr := withImport(newMetadataStoreKMSManager())
			svc := newKMSService(mgr, newMockLogger())
			svc.SetKVStore(&failingPutKVStore{
				mockKVStoreForKMS: &mockKVStoreForKMS{data: map[string][]byte{}},
				putErr:            errProtectionPutDown,
			})
			require.ErrorIs(t, run(svc), errProtectionPutDown)
			assert.Empty(t, mgr.live)
		})
		t.Run(name+" metadata", func(t *testing.T) {
			mgr := withImport(newMetadataStoreKMSManager())
			mgr.storeErr = errMetadataStoreDown
			store := &mockKVStoreForKMS{data: map[string][]byte{}}
			svc := newKMSService(mgr, newMockLogger())
			svc.SetKVStore(store)
			require.ErrorIs(t, run(svc), errMetadataStoreDown)
			assert.Empty(t, mgr.live)
			assert.Empty(t, store.data, "the protection record outlived the rollback")
		})
		t.Run(name+" cleanup failure is reported", func(t *testing.T) {
			mgr := withImport(newMetadataStoreKMSManager())
			mgr.storeErr = errMetadataStoreDown
			mgr.deleteErr = errMetadataDeleteDown
			svc := newKMSService(mgr, newMockLogger())
			err := run(svc)
			require.ErrorIs(t, err, errMetadataStoreDown)
			require.ErrorIs(t, err, errMetadataDeleteDown)
		})
	}
}
