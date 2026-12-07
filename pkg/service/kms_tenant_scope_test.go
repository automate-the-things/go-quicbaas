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
	"bytes"
	"context"
	stderrors "errors"
	"testing"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	quicbaasErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const (
	scopeOwnerTenant = "acme"
	scopeOtherTenant = "globex"
	scopeKeyName     = "acme-key"
	scopeDEKPath     = "acme/dek"
)

// kmsScopeVerb invokes one KMS verb against the object named id.
type kmsScopeVerb func(svc *kmsServiceImpl, ctx context.Context, id string) error

// newTenantScopeKMS returns a KMS service in which the owner tenant holds
// one key and one DEK.
func newTenantScopeKMS(t *testing.T) *kmsServiceImpl {
	t.Helper()
	scopedKeyID := tenantScopedKeyID(scopeOwnerTenant, scopeKeyName)
	mgr := newMockKMSManager()
	mgr.keys[scopedKeyID] = &mockKeyData{
		keyID:     scopeKeyName,
		algorithm: "ECDSA-P256",
		version:   1,
		status:    "enabled",
		createdAt: time.Now(),
	}
	// The production manager reports an absent key as kms.ErrKeyNotFound;
	// the double's default plain error would hide the not-found mapping.
	// Like the manager, it finds a key by the ctx tenant and the key name.
	mgr.rotateKeyFn = func(ctx context.Context, keyID string) (interface{}, error) {
		key, ok := mgr.keys[mockKeyRef(ctx, keyID)]
		if !ok {
			return nil, kms.ErrKeyNotFound
		}
		key.version++
		return &kms.KeyMetadata{KeyID: key.keyID, Algorithm: key.algorithm, Version: int(key.version), State: kms.KeyState(key.status)}, nil
	}
	mgr.revokeKeyFn = func(ctx context.Context, keyID string) error {
		if _, ok := mgr.keys[mockKeyRef(ctx, keyID)]; !ok {
			return kms.ErrKeyNotFound
		}
		return nil
	}
	mgr.deleteKeyFn = func(ctx context.Context, keyID string) error {
		ref := mockKeyRef(ctx, keyID)
		if _, ok := mgr.keys[ref]; !ok {
			return kms.ErrKeyNotFound
		}
		delete(mgr.keys, ref)
		return nil
	}
	svc := newKMSService(mgr, nil)
	svc.SetKVStore(newMockKVStore())
	svc.keyNames.Store(scopedKeyID, scopedKeyID)

	ownerCtx := tenantctx.WithTenant(context.Background(), scopeOwnerTenant)
	_, err := svc.CreateDEK(ownerCtx, &CreateDEKRequest{Path: scopeDEKPath, Algorithm: KeyAlgAES256GCM})
	require.NoError(t, err)
	return svc
}

func kmsKeyScopeVerbs() map[string]kmsScopeVerb {
	return map[string]kmsScopeVerb{
		"GetKey": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.GetKey(ctx, &GetKeyRequest{KeyID: id})
			return err
		},
		"GetPublicKey": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.GetPublicKey(ctx, &GetPublicKeyRequest{KeyID: id})
			return err
		},
		"RotateKey": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.RotateKey(ctx, &RotateKeyRequest{KeyID: id})
			return err
		},
		"RevokeKey": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.RevokeKey(ctx, &RevokeKeyRequest{KeyID: id})
			return err
		},
		"DeleteKey": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.DeleteKey(ctx, &DeleteKeyRequest{KeyID: id, Force: true})
			return err
		},
		"GetKeyMetadata": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.GetKeyMetadata(ctx, &GetKeyMetadataRequest{KeyID: id})
			return err
		},
		"UpdateKeyMetadata": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.UpdateKeyMetadata(ctx, &UpdateKeyMetadataRequest{KeyID: id, Tags: map[string]string{"env": "prod"}})
			return err
		},
		"SetKeyPolicy": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.SetKeyPolicy(ctx, &SetKeyPolicyRequest{
				KeyID:  id,
				Policy: &KeyPolicy{AllowedOperations: []KeyUsage{KeyUsageSign}},
			})
			return err
		},
		"GetKeyPolicy": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.GetKeyPolicy(ctx, &GetKeyPolicyRequest{KeyID: id})
			return err
		},
		"DeleteKeyPolicy": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.DeleteKeyPolicy(ctx, &DeleteKeyPolicyRequest{KeyID: id})
			return err
		},
		"SetKeyRotationPolicy": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.SetKeyRotationPolicy(ctx, &SetKeyRotationPolicyRequest{
				KeyID:  id,
				Policy: &RotationPolicy{Enabled: true, AutoRotate: true, Interval: time.Hour},
			})
			return err
		},
		"GetKeyRotationPolicy": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.GetKeyRotationPolicy(ctx, &GetKeyRotationPolicyRequest{KeyID: id})
			return err
		},
		"DeleteKeyRotationPolicy": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.DeleteKeyRotationPolicy(ctx, &DeleteKeyRotationPolicyRequest{KeyID: id})
			return err
		},
		"UpdateKeyStatus": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.UpdateKeyStatus(ctx, &UpdateKeyStatusRequest{KeyID: id, Status: KeyStatusDisabled})
			return err
		},
		"ListKeyVersions": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.ListKeyVersions(ctx, &ListKeyVersionsRequest{KeyID: id})
			return err
		},
		"SetDefaultKey": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.SetDefaultKey(ctx, &SetDefaultKeyRequest{Name: id})
			return err
		},
		"SetKeySafety": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.SetKeySafety(ctx, &SetKeySafetyRequest{KeyID: id, MaxOperations: 1000})
			return err
		},
		"ClearKeySafety": func(svc *kmsServiceImpl, ctx context.Context, id string) error {
			_, err := svc.ClearKeySafety(ctx, &ClearKeySafetyRequest{KeyID: id})
			return err
		},
	}
}

func kmsDEKScopeVerbs() map[string]kmsScopeVerb {
	return map[string]kmsScopeVerb{
		"GetDEK": func(svc *kmsServiceImpl, ctx context.Context, path string) error {
			_, err := svc.GetDEK(ctx, &GetDEKRequest{Path: path})
			return err
		},
		"RotateDEK": func(svc *kmsServiceImpl, ctx context.Context, path string) error {
			_, err := svc.RotateDEK(ctx, &RotateDEKRequest{Path: path})
			return err
		},
		"DeleteDEK": func(svc *kmsServiceImpl, ctx context.Context, path string) error {
			_, err := svc.DeleteDEK(ctx, &DeleteDEKRequest{Path: path, Force: true})
			return err
		},
		"GetDEKStatus": func(svc *kmsServiceImpl, ctx context.Context, path string) error {
			_, err := svc.GetDEKStatus(ctx, &GetDEKStatusRequest{Path: path})
			return err
		},
		"SetDefaultDEK": func(svc *kmsServiceImpl, ctx context.Context, path string) error {
			_, err := svc.SetDefaultDEK(ctx, &SetDefaultDEKRequest{Path: path})
			return err
		},
		"SetDEKSafety": func(svc *kmsServiceImpl, ctx context.Context, path string) error {
			_, err := svc.SetDEKSafety(ctx, &SetDEKSafetyRequest{Path: path, MaxOperations: 1000})
			return err
		},
		"ClearDEKSafety": func(svc *kmsServiceImpl, ctx context.Context, path string) error {
			_, err := svc.ClearDEKSafety(ctx, &ClearDEKSafetyRequest{Path: path})
			return err
		},
	}
}

// TestKMSService_EveryVerbIsTenantScoped proves that each verb addressing a
// key, policy, rotation policy, metadata, version or DEK resolves the id
// inside the caller's tenant: the owner reaches its object, another tenant
// gets not-found for the same id, and an unbound context is refused.
// tenantScopeCase is one caller context and the outcome a tenant-scoped verb
// must produce for it.
type tenantScopeCase struct {
	name  string
	ctx   context.Context
	check func(t *testing.T, err error)
}

// tenantScopeCases are the three callers every tenant-scoped verb is proved
// against: the owning tenant, another tenant, and a context with no tenant.
func tenantScopeCases() []tenantScopeCase {
	return []tenantScopeCase{
		{
			name: "same tenant succeeds",
			ctx:  tenantctx.WithTenant(context.Background(), scopeOwnerTenant),
			check: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "other tenant gets not found",
			ctx:  tenantctx.WithTenant(context.Background(), scopeOtherTenant),
			check: func(t *testing.T, err error) {
				var qbErr *quicbaasErrors.QBError
				require.True(t, stderrors.As(err, &qbErr), "error %v is not a QBError", err)
				require.Equal(t, quicbaasErrors.ErrNotFound, qbErr.Code)
			},
		},
		{
			name: "unbound context is refused",
			ctx:  context.Background(),
			check: func(t *testing.T, err error) {
				var missing *tenantctx.MissingTenantError
				require.True(t, stderrors.As(err, &missing), "error %v does not wrap MissingTenantError", err)
			},
		},
	}
}

func TestKMSService_EveryVerbIsTenantScoped(t *testing.T) {
	groups := []struct {
		id    string
		verbs map[string]kmsScopeVerb
	}{
		{id: scopeKeyName, verbs: kmsKeyScopeVerbs()},
		{id: scopeDEKPath, verbs: kmsDEKScopeVerbs()},
	}
	cases := tenantScopeCases()

	for _, group := range groups {
		for verbName, verb := range group.verbs {
			for _, tc := range cases {
				t.Run(verbName+"/"+tc.name, func(t *testing.T) {
					svc := newTenantScopeKMS(t)
					tc.check(t, verb(svc, tc.ctx, group.id))
				})
			}
		}
	}
}

const (
	scopeWrappingKey = "wrapper"
	scopeImportedKey = "imported"
)

// newTenantScopeWrapKMS returns a service whose owner tenant holds an
// exportable key and a wrapping key. The manager double binds a wrapped blob
// to the wrapping key id and the AAD, as an AEAD does, so a blob opens only
// under the exact (key, AAD) pair it was sealed with.
func newTenantScopeWrapKMS(t *testing.T) (*kmsServiceImpl, *mockKMSManager) {
	t.Helper()
	mgr := newMockKMSManager()
	for _, name := range []string{scopeKeyName, scopeWrappingKey} {
		id := tenantScopedKeyID(scopeOwnerTenant, name)
		mgr.keys[id] = &mockKeyData{keyID: name, algorithm: string(KeyAlgAES256GCM), version: 1, status: "enabled", createdAt: time.Now()}
	}
	mgr.getKeyFn = func(ctx context.Context, keyID string) (interface{}, error) {
		key, ok := mgr.keys[mockKeyRef(ctx, keyID)]
		if !ok {
			return nil, kms.ErrKeyNotFound
		}
		return &KeyMetadata{KeyID: key.keyID, Algorithm: KeyAlgorithm(key.algorithm), Version: key.version, Status: KeyStatusEnabled, Exportable: true}, nil
	}
	mgr.encryptFn = func(_ context.Context, keyID string, plaintext, aad []byte) ([]byte, error) {
		return append([]byte(keyID+"|"+string(aad)+"|"), plaintext...), nil
	}
	mgr.decryptFn = func(_ context.Context, keyID string, ciphertext, aad []byte) ([]byte, error) {
		binding := []byte(keyID + "|" + string(aad) + "|")
		if !bytes.HasPrefix(ciphertext, binding) {
			return nil, kms.ErrKeyNotFound
		}
		return ciphertext[len(binding):], nil
	}
	return newKMSService(mgr, nil), mgr
}

// exportOwnerKey exports the owner's key under the owner's wrapping key.
func exportOwnerKey(t *testing.T, svc *kmsServiceImpl) *ExportKeyResponse {
	t.Helper()
	resp, err := svc.ExportKey(tenantctx.WithTenant(context.Background(), scopeOwnerTenant), &ExportKeyRequest{
		KeyID:             scopeKeyName,
		WrappingKeyID:     scopeWrappingKey,
		WrappingAlgorithm: "AES-KW",
	})
	require.NoError(t, err)
	return resp
}

func TestKMSService_ExportKey_IsTenantScoped(t *testing.T) {
	for _, tc := range tenantScopeCases() {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := newTenantScopeWrapKMS(t)
			resp, err := svc.ExportKey(tc.ctx, &ExportKeyRequest{
				KeyID:             scopeKeyName,
				WrappingKeyID:     scopeWrappingKey,
				WrappingAlgorithm: "AES-KW",
			})
			tc.check(t, err)
			if err == nil {
				require.Equal(t, scopeKeyName, resp.KeyID, "the caller sees its own key id, not the scoped one")
				require.Equal(t, scopeWrappingKey, resp.WrappingKeyID)
			}
		})
	}
}

func TestKMSService_UnwrapKey_IsTenantScoped(t *testing.T) {
	for _, tc := range tenantScopeCases() {
		t.Run(tc.name, func(t *testing.T) {
			svc, mgr := newTenantScopeWrapKMS(t)
			exported := exportOwnerKey(t, svc)
			resp, err := svc.UnwrapKey(tc.ctx, &UnwrapKeyRequest{
				KeyID:             scopeImportedKey,
				WrappedKey:        exported.WrappedKey,
				WrappingKeyID:     scopeWrappingKey,
				WrappingAlgorithm: "AES-KW",
				Algorithm:         string(KeyAlgAES256GCM),
				SourceKeyID:       scopeKeyName,
				SourceVersion:     exported.Version,
			})
			tc.check(t, err)
			if err == nil {
				require.Equal(t, scopeImportedKey, resp.KeyID)
				require.Contains(t, mgr.keys, tenantScopedKeyID(scopeOwnerTenant, scopeImportedKey), "the key is imported into the caller's tenant")
			}
		})
	}
}

// A blob exported by one tenant must not open for another, even when the
// other tenant owns a wrapping key of the same name: the AAD binds the
// exporting tenant's scoped key id.
func TestKMSService_UnwrapKey_OtherTenantBlobDoesNotOpen(t *testing.T) {
	svc, mgr := newTenantScopeWrapKMS(t)
	exported := exportOwnerKey(t, svc)
	otherWrapper := tenantScopedKeyID(scopeOtherTenant, scopeWrappingKey)
	mgr.keys[otherWrapper] = &mockKeyData{keyID: otherWrapper, algorithm: string(KeyAlgAES256GCM), version: 1, status: "enabled", createdAt: time.Now()}

	_, err := svc.UnwrapKey(tenantctx.WithTenant(context.Background(), scopeOtherTenant), &UnwrapKeyRequest{
		KeyID:             scopeImportedKey,
		WrappedKey:        exported.WrappedKey,
		WrappingKeyID:     scopeWrappingKey,
		WrappingAlgorithm: "AES-KW",
		Algorithm:         string(KeyAlgAES256GCM),
		SourceKeyID:       scopeKeyName,
		SourceVersion:     exported.Version,
	})
	require.Error(t, err)
	// The double reports a blob that fails to open as kms.ErrKeyNotFound.
	require.True(t, stderrors.Is(err, kms.ErrKeyNotFound), "error %v is not the double's open failure", err)
	require.NotContains(t, mgr.keys, tenantScopedKeyID(scopeOtherTenant, scopeImportedKey))
}

// Deleting a key releases its name in the caller's tenant only.
func TestKMSService_DeleteKey_ReleasesOnlyTheCallersName(t *testing.T) {
	ownerID := tenantScopedKeyID(scopeOwnerTenant, scopeKeyName)
	otherID := tenantScopedKeyID(scopeOtherTenant, scopeKeyName)

	for _, tc := range tenantScopeCases() {
		t.Run(tc.name, func(t *testing.T) {
			svc := newTenantScopeKMS(t)
			svc.keyNames.Store(otherID, otherID)

			_, err := svc.DeleteKey(tc.ctx, &DeleteKeyRequest{KeyID: scopeKeyName})
			tc.check(t, err)

			_, ownerKept := svc.keyNames.Load(ownerID)
			_, otherKept := svc.keyNames.Load(otherID)
			require.Equal(t, err != nil, ownerKept, "the owner's name is released only by the owner's delete")
			require.True(t, otherKept, "another tenant's name of the same key is never released")
		})
	}
}

// TestKMSService_ImportKey_RefusesReservedTenantNamespace proves an import
// name inside the "tenant/" namespace is refused before the manager is
// reached: scoping it would let the caller plant a key in another tenant.
func TestKMSService_ImportKey_RefusesReservedTenantNamespace(t *testing.T) {
	mgr := newMockKMSManager()
	imported := false
	mgr.importKeyFn = func(_ context.Context, _ string, _ []byte, _ string) (interface{}, error) {
		imported = true
		return nil, nil
	}
	svc := newKMSService(mgr, nil)
	ownerCtx := tenantctx.WithTenant(context.Background(), scopeOwnerTenant)

	resp, err := svc.ImportKey(ownerCtx, &ImportKeyRequest{
		Name:        kmsTenantKeyPrefix + scopeOtherTenant + "/" + scopeImportedKey,
		KeyMaterial: []byte("key-material"),
	})

	require.Error(t, err)
	require.Nil(t, resp)
	require.True(t, IsInvalidInput(err), "the refusal must carry the invalid-input code, got %v", err)
	require.Contains(t, err.Error(), "reserved tenant namespace")
	require.False(t, imported, "a refused import must never reach the manager")
	require.Empty(t, mgr.keys, "a refused import must write nothing")
}

// TestKMSService_GenerateKey_RefusesReservedTenantNamespace proves a key
// generated outside a tenant cannot take a name inside the "tenant/"
// namespace, where it would collide with a tenant's own key.
func TestKMSService_GenerateKey_RefusesReservedTenantNamespace(t *testing.T) {
	mgr := newMockKMSManager()
	generated := false
	mgr.generateKeyFn = func(_ context.Context, _ *xkmssdk.KeyAttributes) (interface{}, error) {
		generated = true
		return nil, nil
	}
	svc := newKMSService(mgr, nil)

	resp, err := svc.GenerateKey(context.Background(), &GenerateKeyRequest{
		Name:          kmsTenantKeyPrefix + "t1/k",
		KeyAttributes: &xkmssdk.KeyAttributes{SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM},
		Usage:         []KeyUsage{KeyUsageEncrypt, KeyUsageDecrypt},
	})

	require.Error(t, err)
	require.Nil(t, resp)
	require.True(t, IsInvalidInput(err), "the refusal must carry the invalid-input code, got %v", err)
	require.Contains(t, err.Error(), "reserved tenant namespace")
	require.False(t, generated, "a refused generate must never reach the manager")
	require.Empty(t, mgr.keys, "a refused generate must write nothing")
}

// TestKMSService_GenerateKey_TenantNamePrefixInsideTenant checks that a
// tenant may name a key "tenant/...": it is stored under the tenant's own
// prefix and cannot reach another tenant's keys.
func TestKMSService_GenerateKey_TenantNamePrefixInsideTenant(t *testing.T) {
	mgr := newMockKMSManager()
	svc := newKMSService(mgr, nil)
	ownerCtx := tenantctx.WithTenant(context.Background(), scopeOwnerTenant)
	name := kmsTenantKeyPrefix + "reports"

	resp, err := svc.GenerateKey(ownerCtx, &GenerateKeyRequest{
		Name:          name,
		KeyAttributes: &xkmssdk.KeyAttributes{SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM},
		Usage:         []KeyUsage{KeyUsageEncrypt, KeyUsageDecrypt},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Contains(t, mgr.keys, tenantScopedKeyID(scopeOwnerTenant, name), "the key is stored under the tenant's own prefix")

	got, err := svc.GetKey(ownerCtx, &GetKeyRequest{KeyID: name})
	require.NoError(t, err)
	require.NotNil(t, got)
}

// startOwnerReencryption starts a re-encryption in the owner tenant. The
// throttle holds the one-key run open, so the operation is still in progress
// when the test inspects it; cleanup cancels it.
func startOwnerReencryption(t *testing.T, svc *kmsServiceImpl) {
	t.Helper()
	_, err := svc.StartReencryption(tenantctx.WithTenant(context.Background(), scopeOwnerTenant), &StartReencryptionRequest{
		FromVersion:  1,
		ToVersion:    2,
		ThrottleRate: 1,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		svc.reencryptionState.mu.Lock()
		defer svc.reencryptionState.mu.Unlock()
		svc.reencryptionState.cancelFunc()
	})
}

func TestKMSService_StartReencryption_ListsOnlyTheCallersKeys(t *testing.T) {
	cases := []struct {
		name       string
		ctx        context.Context
		wantPrefix string
		wantTenant string
	}{
		{name: "tenant lists its own keys", ctx: tenantctx.WithTenant(context.Background(), scopeOwnerTenant), wantPrefix: "", wantTenant: scopeOwnerTenant},
		{name: "system scope keeps its reach", ctx: systemTenantCtx(), wantPrefix: "", wantTenant: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newTenantScopeKMS(t)
			mgr := svc.kmsManager.(*mockKMSManager)
			var gotPrefix, gotTenant string
			mgr.listKeysFn = func(ctx context.Context, prefix string) ([]interface{}, error) {
				gotPrefix = prefix
				gotTenant = mockCtxTenant(ctx)
				return nil, nil
			}
			_, err := svc.StartReencryption(tc.ctx, &StartReencryptionRequest{FromVersion: 1, ToVersion: 2})
			require.NoError(t, err)
			require.Equal(t, tc.wantPrefix, gotPrefix)
			require.Equal(t, tc.wantTenant, gotTenant, "the manager lists by the caller's ctx tenant")
		})
	}

	t.Run("unbound context is refused", func(t *testing.T) {
		svc := newTenantScopeKMS(t)
		_, err := svc.StartReencryption(context.Background(), &StartReencryptionRequest{FromVersion: 1, ToVersion: 2})
		var missing *tenantctx.MissingTenantError
		require.True(t, stderrors.As(err, &missing), "error %v does not wrap MissingTenantError", err)
	})
}

func TestKMSService_ReencryptionProgressAndCancel_AreTenantScoped(t *testing.T) {
	verbs := map[string]func(svc *kmsServiceImpl, ctx context.Context) error{
		"GetReencryptionProgress": func(svc *kmsServiceImpl, ctx context.Context) error {
			_, err := svc.GetReencryptionProgress(ctx, &GetReencryptionProgressRequest{})
			return err
		},
		"CancelReencryption": func(svc *kmsServiceImpl, ctx context.Context) error {
			return svc.CancelReencryption(ctx)
		},
	}
	for verbName, verb := range verbs {
		for _, tc := range tenantScopeCases() {
			t.Run(verbName+"/"+tc.name, func(t *testing.T) {
				svc := newTenantScopeKMS(t)
				startOwnerReencryption(t, svc)
				tc.check(t, verb(svc, tc.ctx))
			})
		}
	}
}

// Two tenants each own a key named "shared". Each lists, uses and deletes
// only its own. The double binds a ciphertext to the caller's tenant and the
// key id it was handed, as a real KMS binds it to the key.
func TestKMSService_SameNameTwoTenants(t *testing.T) {
	const name = "shared"
	mgr := newMockKMSManager()
	binding := func(ctx context.Context, keyID string) []byte {
		tenant, _ := tenantctx.Lookup(ctx)
		return []byte(tenant + "|" + keyID + "|")
	}
	mgr.encryptFn = func(ctx context.Context, keyID string, plaintext, _ []byte) ([]byte, error) {
		return append(binding(ctx, keyID), plaintext...), nil
	}
	mgr.decryptFn = func(ctx context.Context, keyID string, ciphertext, _ []byte) ([]byte, error) {
		b := binding(ctx, keyID)
		if !bytes.HasPrefix(ciphertext, b) {
			return nil, kms.ErrKeyNotFound
		}
		return ciphertext[len(b):], nil
	}
	svc := newKMSService(mgr, nil)
	svc.SetKVStore(newMockKVStore())
	crypt := newCryptoService(kmsBackedCrypto{mgr: mgr}, mgr, nil, nil)

	acme := tenantctx.WithTenant(context.Background(), scopeOwnerTenant)
	globex := tenantctx.WithTenant(context.Background(), scopeOtherTenant)
	ciphertexts := map[string][]byte{}
	for tenant, ctx := range map[string]context.Context{scopeOwnerTenant: acme, scopeOtherTenant: globex} {
		_, err := svc.GenerateKey(ctx, &GenerateKeyRequest{
			Name:          name,
			Usage:         []KeyUsage{KeyUsageEncrypt, KeyUsageDecrypt},
			KeyAttributes: &xkmssdk.KeyAttributes{SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM},
		})
		require.NoError(t, err, "tenant %s creates %q", tenant, name)
		enc, err := crypt.Encrypt(ctx, &EncryptRequest{KeyID: name, Plaintext: []byte(tenant)})
		require.NoError(t, err)
		ciphertexts[tenant] = enc.Ciphertext
	}

	for _, ctx := range []context.Context{acme, globex} {
		list, err := svc.ListKeys(ctx, &ListKeysRequest{})
		require.NoError(t, err)
		require.Len(t, list.Keys, 1, "a tenant lists only its own key")
		require.Equal(t, name, list.Keys[0].KeyID)
	}

	_, err := crypt.Decrypt(globex, &DecryptRequest{KeyID: name, Ciphertext: ciphertexts[scopeOwnerTenant]})
	require.Error(t, err, "globex must not open acme's ciphertext")

	_, err = svc.DeleteKey(acme, &DeleteKeyRequest{KeyID: name, Force: true})
	require.NoError(t, err)
	meta, err := svc.GetKeyMetadata(globex, &GetKeyMetadataRequest{KeyID: name})
	require.NoError(t, err, "acme's delete leaves globex's key")
	require.NotNil(t, meta.Metadata)
}

// kmsBackedCrypto is a crypto manager double that encrypts and decrypts
// through the KMS manager double, as the production crypto manager does.
type kmsBackedCrypto struct {
	interfaces.CryptoManager
	mgr *mockKMSManager
}

func (c kmsBackedCrypto) Encrypt(ctx context.Context, keyID string, plaintext, aad []byte) ([]byte, error) {
	return c.mgr.Encrypt(ctx, keyID, plaintext, aad)
}

func (c kmsBackedCrypto) Decrypt(ctx context.Context, keyID string, ciphertext, aad []byte) ([]byte, error) {
	return c.mgr.Decrypt(ctx, keyID, ciphertext, aad)
}
