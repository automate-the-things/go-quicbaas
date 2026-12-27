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

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/crypto"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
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

// TestCryptoSign_RefusesThePolicySigningKey asserts a caller's Sign cannot use
// its tenant's policy-signing key, while the document service, which signs
// through the crypto manager, still can.
func TestCryptoSign_RefusesThePolicySigningKey(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()
	ops := crypto.NewMemoryCryptoManager(manager)
	kmsSvc := newKMSService(manager, newMockLogger())
	cryptoSvc := newCryptoService(ops, manager, newMockLogger(), nil)
	ctx := tenantctx.WithTenant(context.Background(), scopeOwnerTenant)
	name := xkmssign.KeyName(scopeOwnerTenant)
	_, err := kmsSvc.GenerateKey(ctx, &GenerateKeyRequest{
		Name: name,
		KeyAttributes: &xkmssdk.KeyAttributes{
			KeyType:       xkmssdk.KeyTypeSigning,
			KeyAlgorithm:  x509.ECDSA,
			ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
		},
		Usage: []KeyUsage{KeyUsageSign, KeyUsageVerify},
	})
	require.NoError(t, err)

	_, err = cryptoSvc.Sign(ctx, &SignRequest{KeyID: name, Message: []byte("forged policy"), HashAlgorithm: HashAlgSHA256})
	requirePolicyKeyRefused(t, err)

	sig, err := ops.Sign(ctx, xkmssign.DefaultKeyFor(scopeOwnerTenant), []byte("policy"), xkmssign.HashAlgorithm, false)
	require.NoError(t, err)
	require.NotEmpty(t, sig)
}

// TestKMSService_PolicySigningKeyMaterialStaysInside asserts no KMS verb sets
// or releases the material of a tenant's policy-signing key.
func TestKMSService_PolicySigningKeyMaterialStaysInside(t *testing.T) {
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
		exported := exportOwnerKey(t, svc)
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
}
