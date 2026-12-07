package kms

import (
	"context"
	"strings"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// TestXKMSBackend_TenantScopedKeyID_RealXKMS creates a tenant-scoped key (its
// ID carries "/", which go-xkms refuses in a key name) on a real software
// backend, encrypts and decrypts with it, and lists it back under its
// quicbaas ID, also from a second backend whose metadata cache is empty, so
// the ID is decoded from the name go-xkms stored.
func TestXKMSBackend_TenantScopedKeyID_RealXKMS(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()

	newBackend := func() *XKMSBackend {
		b, err := NewXKMSBackend(&XKMSBackendConfig{
			BackendType: config.BackendTypeSoftware,
			Logger:      &mockLogger{},
		})
		require.NoError(t, err)
		return b
	}
	backend := newBackend()

	ctx := context.Background()
	const keyID = "tenant/alice/k1"
	attrs := &xkmssdk.KeyAttributes{
		CN:                 keyID,
		StoreType:          xkmssdk.StoreType("software"),
		KeyType:            xkmssdk.KeyTypeEncryption,
		SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
	}
	meta, err := backend.CreateKey(ctx, attrs)
	require.NoError(t, err)
	assert.Equal(t, keyID, meta.KeyID)
	assert.Equal(t, keyID, attrs.CN, "CreateKey must not rewrite the caller's attrs")

	plaintext := []byte("tenant secret")
	aad := []byte("tenant/alice")
	ciphertext, err := backend.Encrypt(ctx, keyID, plaintext, aad)
	require.NoError(t, err)
	decrypted, err := backend.Decrypt(ctx, keyID, ciphertext, aad)
	require.NoError(t, err)
	assert.Equal(t, plaintext, decrypted)

	listedIDs := func(b *XKMSBackend, prefix string) []string {
		keys, _, err := b.ListKeys(ctx, prefix, 0)
		require.NoError(t, err)
		ids := make([]string, 0, len(keys))
		for _, k := range keys {
			ids = append(ids, k.KeyID)
		}
		return ids
	}
	assert.Contains(t, listedIDs(backend, "tenant/alice/"), keyID)

	fresh := newBackend()
	ids := listedIDs(fresh, "tenant/alice/")
	assert.Equal(t, []string{keyID}, ids)
	for _, id := range listedIDs(fresh, "") {
		assert.False(t, strings.HasPrefix(id, xkmsEncodedKeyNamePrefix), "listed an encoded name: %q", id)
	}

	decrypted, err = fresh.Decrypt(ctx, keyID, ciphertext, aad)
	require.NoError(t, err)
	assert.Equal(t, plaintext, decrypted)
}

// TestXKMSKeyName maps quicbaas key IDs to go-xkms key names and back.
