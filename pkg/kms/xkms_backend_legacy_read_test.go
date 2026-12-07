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

package kms

import (
	"context"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// newLegacyReadTestBackend is a backend over the shared go-xkms service and
// key-name store, with its own empty metadata cache (a restarted node).
func newLegacyReadTestBackend(t *testing.T, store xkmssdk.StorageBackend) *XKMSBackend {
	t.Helper()
	b, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType:  config.BackendTypeSoftware,
		Logger:       &mockLogger{},
		KeyNameStore: store,
	})
	require.NoError(t, err)
	return b
}

// TestXKMSBackend_PreRegistryRotatedTenantKeyStaysReadable pins the read
// fallback for a tenant key rotated before the version registry existed and
// not named as legacy rotated: the registry records it at version 1, yet its
// v2 and v3 ciphertexts still decrypt through the stored versions whose owner
// records name the key. The read never writes the registry, rotation stays
// refused, and a version-named key owned by another key is never used.
func TestXKMSBackend_PreRegistryRotatedTenantKeyStaysReadable(t *testing.T) {
	ctx := context.Background()
	store := newKeyNameGuardXKMS(t)
	const id = "tenant/acme/ledger"

	legacy := newLegacyReadTestBackend(t, store)
	_, err := legacy.CreateKey(ctx, legacy.algorithmToKeyAttributes(id, AlgAES256GCM))
	require.NoError(t, err)
	plaintexts := [][]byte{[]byte("sealed under v1"), []byte("sealed under v2"), []byte("sealed under v3")}
	ciphertexts := make([][]byte, 0, len(plaintexts))
	for i, p := range plaintexts {
		if i > 0 {
			_, err = legacy.RotateKey(ctx, id)
			require.NoError(t, err)
		}
		ct, err := legacy.Encrypt(ctx, id, p, nil)
		require.NoError(t, err)
		v, err := CiphertextKeyVersion(ct)
		require.NoError(t, err)
		require.Equal(t, uint64(i+1), v)
		ciphertexts = append(ciphertexts, ct)
	}

	registry := kvstore.NewMemory()
	upgraded := newLegacyReadTestBackend(t, store)
	upgraded.SetKeyRegistry(registry)
	current, err := upgraded.CurrentVersion(ctx, id)
	require.NoError(t, err)
	require.Equal(t, 1, current, "an un-named pre-registry key migrates at version 1")
	versionKey := upgraded.versionRecordKey(id)
	before, err := registry.Get(ctx, versionKey)
	require.NoError(t, err)
	require.Equal(t, "1", string(before))

	for i, ct := range ciphertexts {
		got, err := freshRegistryBackend(t, store, registry).Decrypt(ctx, id, ct, nil)
		require.NoError(t, err, "version %d ciphertext of the pre-registry key decrypts", i+1)
		assert.Equal(t, plaintexts[i], got)
	}

	after, err := registry.Get(ctx, versionKey)
	require.NoError(t, err)
	assert.Equal(t, "1", string(after), "the read path does not adopt the stored versions")
	current, err = upgraded.CurrentVersion(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, 1, current)
	_, err = upgraded.RotateKey(ctx, id)
	assert.Error(t, err, "rotation of the un-named key stays refused while its versions are stored")
	after, err = registry.Get(ctx, versionKey)
	require.NoError(t, err)
	assert.Equal(t, "1", string(after))

	// A key whose stored version name is owned by another key: its relabelled
	// version-2 ciphertext is refused, never decrypted with that material.
	const other = "tenant/acme/journal"
	_, err = legacy.CreateKey(ctx, legacy.algorithmToKeyAttributes(other, AlgAES256GCM))
	require.NoError(t, err)
	foreignAttrs := legacy.xkmsKeyAttributes(legacy.buildVersionedKeyID(other, 2), AlgAES256GCM)
	_, err = dbxkms.GenerateSymmetricKey(ctx, "software", foreignAttrs)
	require.NoError(t, err)
	require.NoError(t, legacy.claimXKMSKeyAs(ctx, foreignAttrs, id))

	ct, err := upgraded.Encrypt(ctx, other, []byte("journal"), nil)
	require.NoError(t, err)
	enc, err := upgraded.deserializeEncryptedData(ct)
	require.NoError(t, err)
	enc.Metadata[keyVersionMetadataKey] = []byte("2")
	forged, err := upgraded.serializeEncryptedData(enc)
	require.NoError(t, err)
	_, err = freshRegistryBackend(t, store, registry).Decrypt(ctx, other, forged, nil)
	assert.ErrorIs(t, err, ErrLegacyVersionMigrationRequired,
		"a version name owned by another key is not this key's version")
	otherRecord, err := registry.Get(ctx, upgraded.versionRecordKey(other))
	require.NoError(t, err)
	assert.Equal(t, "1", string(otherRecord))
}

// freshRegistryBackend is a backend with an empty metadata cache over the
// shared store and the given key registry.
func freshRegistryBackend(t *testing.T, store xkmssdk.StorageBackend, registry interfaces.KVStore) *XKMSBackend {
	t.Helper()
	b := newLegacyReadTestBackend(t, store)
	b.SetKeyRegistry(registry)
	return b
}
