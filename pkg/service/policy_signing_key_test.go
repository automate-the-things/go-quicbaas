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
	"crypto/elliptic"
	"crypto/x509"
	stderrors "errors"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/crypto"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/xkmssign"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func requirePolicyKeyRefused(t *testing.T, err error) {
	t.Helper()
	var qbErr *errors.QBError
	require.True(t, stderrors.As(err, &qbErr), "want a typed refusal, got %v", err)
	require.Equal(t, errors.ErrForbidden, qbErr.Code)
	require.Contains(t, err.Error(), "policy signing key")
}

// policySigningKeyAttributes are the attributes the document service makes the
// policy signing key with.
func policySigningKeyAttributes(id string) *xkmssdk.KeyAttributes {
	return &xkmssdk.KeyAttributes{
		CN:            id,
		KeyType:       xkmssdk.KeyTypeSigning,
		KeyAlgorithm:  x509.ECDSA,
		ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
	}
}

// TestCryptoSign_RefusesThePolicySigningKey asserts Sign refuses the policy
// signing key by name and the crypto manager, which the document service signs
// through, accepts it.
func TestCryptoSign_RefusesThePolicySigningKey(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()
	ops := crypto.NewMemoryCryptoManager(manager)
	cryptoSvc := newCryptoService(ops, manager, newMockLogger(), nil)
	ctx := tenantctx.WithTenant(context.Background(), scopeOwnerTenant)
	name := xkmssign.KeyName(scopeOwnerTenant)
	_, err := manager.GenerateKey(ctx, policySigningKeyAttributes(xkmssign.DefaultKeyFor(scopeOwnerTenant)))
	require.NoError(t, err)

	_, err = cryptoSvc.Sign(ctx, &SignRequest{KeyID: name, Message: []byte("payload"), HashAlgorithm: HashAlgSHA256})
	requirePolicyKeyRefused(t, err)

	sig, err := ops.Sign(ctx, xkmssign.DefaultKeyFor(scopeOwnerTenant), []byte("policy"), xkmssign.HashAlgorithm, false)
	require.NoError(t, err)
	require.NotEmpty(t, sig)
}

// TestCryptoService_RefusesThePolicySigningKey asserts every crypto verb that
// uses a key refuses the policy signing key under each name of it, and that
// Verify, which only reads the public half, accepts it.
func TestCryptoService_RefusesThePolicySigningKey(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()
	ops := crypto.NewMemoryCryptoManager(manager)
	svc := newCryptoService(ops, manager, newMockLogger(), nil)
	ctx := tenantctx.WithTenant(context.Background(), scopeOwnerTenant)
	id := xkmssign.DefaultKeyFor(scopeOwnerTenant)
	_, err := manager.GenerateKey(ctx, policySigningKeyAttributes(id))
	require.NoError(t, err)

	data := []byte("0123456789abcdef0123456789abcdef")
	dataKey := &xkmssdk.KeyAttributes{KeyType: xkmssdk.KeyTypeEncryption, SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM}
	verbs := map[string]func(ctx context.Context, keyID string) error{
		"encrypt": func(ctx context.Context, keyID string) error {
			_, err := svc.Encrypt(ctx, &EncryptRequest{KeyID: keyID, Plaintext: data})
			return err
		},
		"decrypt": func(ctx context.Context, keyID string) error {
			_, err := svc.Decrypt(ctx, &DecryptRequest{KeyID: keyID, Ciphertext: data})
			return err
		},
		"rewrap": func(ctx context.Context, keyID string) error {
			_, err := svc.Rewrap(ctx, &RewrapRequest{KeyID: keyID, Ciphertext: data})
			return err
		},
		"encrypt batch": func(ctx context.Context, keyID string) error {
			_, err := svc.EncryptBatch(ctx, &EncryptBatchRequest{KeyID: keyID, Items: []BatchEncryptItem{{Plaintext: data}}})
			return err
		},
		"decrypt batch": func(ctx context.Context, keyID string) error {
			_, err := svc.DecryptBatch(ctx, &DecryptBatchRequest{KeyID: keyID, Items: []BatchDecryptItem{{Ciphertext: data}}})
			return err
		},
		"data key": func(ctx context.Context, keyID string) error {
			_, err := svc.GenerateDataKey(ctx, &GenerateDataKeyRequest{KeyID: keyID, KeyAttributes: dataKey})
			return err
		},
		"wrapped data key": func(ctx context.Context, keyID string) error {
			_, err := svc.GenerateWrappedDataKey(ctx, &GenerateWrappedDataKeyRequest{KeyID: keyID, KeyAttributes: dataKey})
			return err
		},
		"sign": func(ctx context.Context, keyID string) error {
			_, err := svc.Sign(ctx, &SignRequest{KeyID: keyID, Message: data, HashAlgorithm: HashAlgSHA256})
			return err
		},
		"mac": func(ctx context.Context, keyID string) error {
			_, err := svc.GenerateHMAC(ctx, &HMACRequest{KeyID: keyID, Message: data, HashAlgorithm: HashAlgSHA256})
			return err
		},
		"verify mac": func(ctx context.Context, keyID string) error {
			_, err := svc.VerifyHMAC(ctx, &VerifyHMACRequest{KeyID: keyID, Message: data, HMAC: data, HashAlgorithm: HashAlgSHA256})
			return err
		},
	}
	name := xkmssign.KeyName(scopeOwnerTenant)
	system := tenantctx.WithTenant(context.Background(), qrdbsdk.SystemTenantID)
	for verb, call := range verbs {
		t.Run(verb, func(t *testing.T) {
			requirePolicyKeyRefused(t, call(ctx, name))
			requirePolicyKeyRefused(t, call(ctx, name+"_v2"))
			requirePolicyKeyRefused(t, call(system, name))
		})
	}

	sig, err := ops.Sign(ctx, id, data, xkmssign.HashAlgorithm, false)
	require.NoError(t, err)
	verified, err := svc.Verify(ctx, &VerifyRequest{KeyID: name, Message: data, Signature: sig, HashAlgorithm: HashAlgSHA256})
	require.NoError(t, err)
	require.True(t, verified.Valid)
}

// TestKMSService_PolicySigningKeyLifecycle asserts the KMS verbs that make,
// revoke, delete or disable a key refuse the policy signing key by name, and
// that the tenant still reads, rotates and enables it.
func TestKMSService_PolicySigningKeyLifecycle(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()
	svc := newKMSService(manager, newMockLogger())
	ctx := tenantctx.WithTenant(context.Background(), scopeOwnerTenant)
	name, id := xkmssign.KeyName(scopeOwnerTenant), xkmssign.DefaultKeyFor(scopeOwnerTenant)

	_, err := svc.GenerateKey(ctx, &GenerateKeyRequest{
		Name:          name,
		KeyAttributes: policySigningKeyAttributes(""),
		Usage:         []KeyUsage{KeyUsageSign, KeyUsageVerify},
	})
	requirePolicyKeyRefused(t, err)
	_, err = manager.GetKey(ctx, id)
	require.ErrorIs(t, err, kms.ErrKeyNotFound)

	_, err = manager.GenerateKey(ctx, policySigningKeyAttributes(id))
	require.NoError(t, err)
	_, err = svc.RevokeKey(ctx, &RevokeKeyRequest{KeyID: name, Reason: "test"})
	requirePolicyKeyRefused(t, err)
	_, err = svc.UpdateKeyStatus(ctx, &UpdateKeyStatusRequest{KeyID: name, Status: KeyStatusDisabled})
	requirePolicyKeyRefused(t, err)
	_, err = svc.DeleteKey(ctx, &DeleteKeyRequest{KeyID: name, Force: true})
	requirePolicyKeyRefused(t, err)

	_, err = svc.GetKey(ctx, &GetKeyRequest{KeyID: name})
	require.NoError(t, err)
	_, err = svc.RotateKey(ctx, &RotateKeyRequest{KeyID: name, RetainOldVersion: true})
	require.NoError(t, err)
	_, err = svc.UpdateKeyStatus(ctx, &UpdateKeyStatusRequest{KeyID: name, Status: KeyStatusEnabled})
	require.NoError(t, err)
	_, err = svc.UpdateKeyStatus(ctx, &UpdateKeyStatusRequest{KeyID: name, Version: 1, Status: KeyStatusDisabled})
	require.NoError(t, err, "a generation that was rotated out can be retired")
}

// TestKMSService_RefusesThePolicySigningKey asserts the KMS verbs refuse the
// policy signing key by name.
func TestKMSService_RefusesThePolicySigningKey(t *testing.T) {
	name := xkmssign.KeyName(scopeOwnerTenant)
	ctx := tenantctx.WithTenant(context.Background(), scopeOwnerTenant)

	t.Run("import", func(t *testing.T) {
		svc, mgr := newTenantScopeWrapKMS(t)
		_, err := svc.ImportKey(ctx, &ImportKeyRequest{
			Name:        name,
			KeyMaterial: []byte("0123456789abcdef0123456789abcdef"),
			KeyAttributes: &xkmssdk.KeyAttributes{
				KeyType:            xkmssdk.KeyTypeEncryption,
				SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
			},
		})
		requirePolicyKeyRefused(t, err)
		require.NotContains(t, mgr.keys, xkmssign.DefaultKeyFor(scopeOwnerTenant))
	})
	t.Run("unwrap", func(t *testing.T) {
		svc, mgr := newTenantScopeWrapKMS(t)
		exported := ownerWrappedKey(t, mgr)
		_, err := svc.UnwrapKey(ctx, &UnwrapKeyRequest{
			KeyID:             name,
			WrappedKey:        exported.WrappedKey,
			WrappingKeyID:     scopeWrappingKey,
			WrappingAlgorithm: "AES-KW",
			Algorithm:         string(KeyAlgAES256GCM),
			SourceKeyID:       scopeKeyName,
			SourceVersion:     exported.Version,
		})
		requirePolicyKeyRefused(t, err)
		require.NotContains(t, mgr.keys, xkmssign.DefaultKeyFor(scopeOwnerTenant))
	})
	t.Run("export", func(t *testing.T) {
		svc, mgr := newTenantScopeWrapKMS(t)
		id := xkmssign.DefaultKeyFor(scopeOwnerTenant)
		mgr.keys[id] = &mockKeyData{keyID: id, version: 1, status: "enabled", createdAt: time.Now()}
		_, err := svc.ExportKey(ctx, &ExportKeyRequest{KeyID: name, WrappingKeyID: scopeWrappingKey, WrappingAlgorithm: "AES-KW"})
		requirePolicyKeyRefused(t, err)
	})
	t.Run("export under it", func(t *testing.T) {
		svc, mgr := newTenantScopeWrapKMS(t)
		id := xkmssign.DefaultKeyFor(scopeOwnerTenant)
		mgr.keys[id] = &mockKeyData{keyID: id, version: 1, status: "enabled", createdAt: time.Now()}
		_, err := svc.ExportKey(ctx, &ExportKeyRequest{KeyID: scopeKeyName, WrappingKeyID: name, WrappingAlgorithm: "AES-KW"})
		requirePolicyKeyRefused(t, err)
	})
	t.Run("unwrap under it", func(t *testing.T) {
		svc, mgr := newTenantScopeWrapKMS(t)
		exported := ownerWrappedKey(t, mgr)
		id := xkmssign.DefaultKeyFor(scopeOwnerTenant)
		mgr.keys[id] = &mockKeyData{keyID: id, version: 1, status: "enabled", createdAt: time.Now()}
		_, err := svc.UnwrapKey(ctx, &UnwrapKeyRequest{
			KeyID:             "restored",
			WrappedKey:        exported.WrappedKey,
			WrappingKeyID:     name,
			WrappingAlgorithm: "AES-KW",
			Algorithm:         string(KeyAlgAES256GCM),
			SourceKeyID:       scopeKeyName,
			SourceVersion:     exported.Version,
		})
		requirePolicyKeyRefused(t, err)
	})
}
