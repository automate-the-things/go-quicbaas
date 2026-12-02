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

package kms

import (
	"context"
	"testing"

	"github.com/jeremyhahn/go-xkms/pkg/api/transport"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// newPortedXKMS initializes go-xkms with one software backend over a memory
// key store that outlives the XKMSBackend instances built on it, so a new
// backend reads the keys an earlier one wrote (a restart).
func newPortedXKMS(t *testing.T) {
	t.Helper()

	dbxkms.Reset()
	t.Cleanup(dbxkms.Reset)

	memStorage, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)
	certStorage, err := xkmssdk.NewMemoryBackend()
	require.NoError(t, err)

	swBackend, err := xkmssdk.NewSoftwareBackend(&xkmssdk.SoftwareBackendConfig{
		KeyStorage: memStorage,
	})
	require.NoError(t, err)

	ks, err := xkmssdk.NewServiceBackend(&xkmssdk.ServiceBackendConfig{
		Backend:     swBackend,
		CertStorage: certStorage,
	})
	require.NoError(t, err)

	require.NoError(t, dbxkms.Initialize(&dbxkms.Config{
		DefaultBackend: "software",
		Backends: map[string]xkmssdk.ServiceBackend{
			"software": ks,
		},
		Logger: &mockLogger{},
	}))
}

// newPortedBackend builds a fresh software XKMSBackend through the factory,
// with no cached metadata.
func newPortedBackend(t *testing.T, ctx context.Context) *XKMSBackend {
	t.Helper()
	factory, err := NewBackendFactory(&BackendFactoryConfig{Logger: &mockLogger{}})
	require.NoError(t, err)
	require.NoError(t, factory.InitializeFromXKMS(ctx, nil))
	b, err := factory.Registry().Get("software")
	require.NoError(t, err)
	kb, ok := b.(*XKMSBackend)
	require.True(t, ok)
	return kb
}

func portedListedKeyIDs(t *testing.T, ctx context.Context, kb *XKMSBackend, prefix string) []string {
	t.Helper()
	keys, _, err := kb.ListKeys(ctx, prefix, 0)
	require.NoError(t, err)
	ids := make([]string, 0, len(keys))
	for _, k := range keys {
		ids = append(ids, k.KeyID)
	}
	return ids
}

// A tenant key of every symmetric and signing algorithm resolves to its
// algorithm, and serves its earlier ciphertext or public key, on a backend
// built after the key was made.
func TestXKMSBackend_EverySymmetricAlgorithmResolvesAfterRestart(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	newPortedXKMS(t)
	kb := newPortedBackend(t, ctx)

	for _, alg := range []string{AlgAES128GCM, AlgAES192GCM, AlgAES256GCM, AlgChaCha20Poly1305, AlgXChaCha20Poly1305} {
		t.Run(alg, func(t *testing.T) {
			id := "restart-" + alg
			_, err := kb.CreateKey(ctx, kb.algorithmToKeyAttributes(id, alg))
			require.NoError(t, err)
			ct, err := kb.Encrypt(ctx, id, []byte("survives a restart"), nil)
			require.NoError(t, err)

			kbR := newPortedBackend(t, ctx)
			meta, err := kbR.GetKeyMetadata(ctx, id)
			require.NoError(t, err)
			require.Equal(t, alg, meta.Algorithm)
			pt, err := kbR.Decrypt(ctx, id, ct, nil)
			require.NoError(t, err)
			require.Equal(t, []byte("survives a restart"), pt)
		})
	}

	for _, alg := range []string{AlgECDSAP256, AlgEd25519, AlgRSA3072} {
		t.Run(alg, func(t *testing.T) {
			id := "restart-" + alg
			_, err := kb.CreateKey(ctx, kb.algorithmToKeyAttributes(id, alg))
			require.NoError(t, err)
			pub, err := kb.ExportPublicKey(ctx, id)
			require.NoError(t, err)

			kbR := newPortedBackend(t, ctx)
			meta, err := kbR.GetKeyMetadata(ctx, id)
			require.NoError(t, err)
			require.Equal(t, alg, meta.Algorithm)
			pubR, err := kbR.ExportPublicKey(ctx, id)
			require.NoError(t, err)
			require.Equal(t, pub, pubR)
		})
	}
}

// Deleting a tenant key that was never made is not-found, on a warm backend
// and on one built afterwards.
func TestXKMSBackend_DeleteKey_NotFoundWithoutRecordReturnsNotFound(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	newPortedXKMS(t)
	kb := newPortedBackend(t, ctx)
	require.ErrorIs(t, kb.DeleteKey(ctx, "never-k"), ErrKeyNotFound)
	require.ErrorIs(t, newPortedBackend(t, ctx).DeleteKey(ctx, "never-k"), ErrKeyNotFound)
}

// A signing key go-xkms holds under the name with no tenant is not a
// tenant's key of that name: the tenant can neither verify nor sign with it.
func TestXKMSBackend_VerifyRefusesNativeSigningKey(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	newPortedXKMS(t)
	kb := newPortedBackend(t, ctx)
	const id = "native-verify-k"

	svc, err := xkmssdk.Get()
	require.NoError(t, err)
	_, err = svc.GenerateKey(context.Background(), &transport.GenerateKeyRequest{
		KeyID: id, Backend: "software", KeyType: "signing", Algorithm: "ed25519",
	})
	require.NoError(t, err)

	ok, err := kb.Verify(ctx, id, make([]byte, 32), make([]byte, 64), AlgEd25519)
	require.ErrorIs(t, err, ErrKeyNotFound)
	require.False(t, ok)
	_, err = kb.Sign(ctx, id, make([]byte, 32), AlgEd25519)
	require.ErrorIs(t, err, ErrKeyNotFound)
}

// A rotated tenant key's version is reachable only through its key: the
// version's own name is not a key, and a forged version label does not
// decrypt through it.
func TestXKMSBackend_RotatedTenantVersionIsOnlyItsParentsVersion(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	newPortedXKMS(t)
	kb := newPortedBackend(t, ctx)
	id := "k"
	v2 := kb.buildVersionedKeyID(id, 2)

	_, err := kb.CreateKey(ctx, kb.algorithmToKeyAttributes(id, AlgAES256GCM))
	require.NoError(t, err)
	ct1, err := kb.Encrypt(ctx, id, []byte("one"), nil)
	require.NoError(t, err)
	_, err = kb.RotateKey(ctx, id)
	require.NoError(t, err)
	ct2, err := kb.Encrypt(ctx, id, []byte("two"), nil)
	require.NoError(t, err)

	pt, err := kb.Decrypt(ctx, id, ct1, nil)
	require.NoError(t, err)
	require.Equal(t, []byte("one"), pt)
	pt, err = kb.Decrypt(ctx, id, ct2, nil)
	require.NoError(t, err)
	require.Equal(t, []byte("two"), pt)

	_, err = kb.GetKeyMetadata(ctx, v2)
	require.ErrorIs(t, err, ErrKeyNotFound)
	_, err = kb.Encrypt(ctx, v2, []byte("x"), nil)
	require.Error(t, err)
	require.Equal(t, []string{id}, portedListedKeyIDs(t, ctx, kb, ""))
	_, err = kb.RotateKey(ctx, v2)
	require.Error(t, err)
	require.ErrorIs(t, kb.DeleteKey(ctx, v2), ErrKeyNotFound)
	pt, err = kb.Decrypt(ctx, id, ct2, nil)
	require.NoError(t, err, "a refused delete of the version leaves it usable through its key")
	require.Equal(t, []byte("two"), pt)

	// A version-2 ciphertext relabelled as version 1 and sent to the
	// version's own name must not decrypt.
	enc, err := kb.deserializeEncryptedData(ct2)
	require.NoError(t, err)
	enc.Metadata[keyVersionMetadataKey] = []byte("1")
	forged, err := kb.serializeEncryptedData(enc)
	require.NoError(t, err)
	_, err = kb.Decrypt(ctx, v2, forged, nil)
	require.Error(t, err)
}
