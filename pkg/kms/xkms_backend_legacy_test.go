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
	stderrors "errors"
	"fmt"
	"os"
	"strings"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// seedLegacySymmetricKey stores a symmetric key the way the backend did before
// symmetric keys moved to KeyTypeSecret — under KeyTypeEncryption — and
// returns ciphertext it encrypted, tagged with version, as the backend
// serialized it.
func seedLegacySymmetricKey(t *testing.T, backend *XKMSBackend, name string, version int, plaintext []byte) []byte {
	t.Helper()
	ctx := context.Background()
	_, err := dbxkms.GenerateSymmetricKey(ctx, "software", &xkmssdk.KeyAttributes{
		CN:                 name,
		StoreType:          xkmssdk.StoreType("software"),
		KeyType:            xkmssdk.KeyTypeEncryption,
		SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
	})
	require.NoError(t, err)
	encrypted, err := dbxkms.Encrypt(ctx, "software:encryption:aes256-gcm:"+name, plaintext, &xkmssdk.EncryptOptions{})
	require.NoError(t, err)
	if encrypted.Metadata == nil {
		encrypted.Metadata = make(map[string][]byte)
	}
	encrypted.Metadata[keyVersionMetadataKey] = []byte{byte('0' + version)}
	ciphertext, err := backend.serializeEncryptedData(encrypted)
	require.NoError(t, err)
	return ciphertext
}

// seedLegacySymmetricVersion stores version of parent under
// legacySymmetricKeyType as RotateKey wrote it before the type changed: the
// "<parent>_v<n>" material plus an ownership record naming parent, which a
// literal version needs to be owned as parent's version (see ownsXKMSKeyAs).
func seedLegacySymmetricVersion(t *testing.T, backend *XKMSBackend, parent string, version int, plaintext []byte) []byte {
	t.Helper()
	versionedKeyID := backend.buildVersionedKeyID(parent, version)
	ciphertext := seedLegacySymmetricKey(t, backend, versionedKeyID, version, plaintext)
	attrs := backend.xkmsKeyAttributes(versionedKeyID, AlgAES256GCM)
	attrs.KeyType = legacySymmetricKeyType
	require.NoError(t, backend.claimXKMSKeyAs(context.Background(), attrs, parent))
	return ciphertext
}

// seedEncodedLegacySymmetricKey stores keyID, an ID whose go-xkms name is
// encoded, under the legacy type with the ownership record the backend wrote
// before the upgrade (as parent's version when parent is set), and returns
// ciphertext it encrypted plus its attributes.
func seedEncodedLegacySymmetricKey(t *testing.T, backend *XKMSBackend, keyID, parent string, version int, plaintext []byte) ([]byte, *xkmssdk.KeyAttributes) {
	t.Helper()
	ctx := context.Background()
	attrs := backend.xkmsKeyAttributes(keyID, AlgAES256GCM)
	attrs.KeyType = legacySymmetricKeyType
	_, encoded := decodeXKMSKeyName(attrs.CN)
	require.True(t, encoded)
	_, err := dbxkms.GenerateSymmetricKey(ctx, "software", attrs)
	require.NoError(t, err)
	require.NoError(t, backend.claimXKMSKeyAs(ctx, attrs, parent))
	encrypted, err := dbxkms.Encrypt(ctx, backend.xkmsKeyIdentity(attrs), plaintext, &xkmssdk.EncryptOptions{})
	require.NoError(t, err)
	if encrypted.Metadata == nil {
		encrypted.Metadata = make(map[string][]byte)
	}
	encrypted.Metadata[keyVersionMetadataKey] = []byte{byte('0' + version)}
	ciphertext, err := backend.serializeEncryptedData(encrypted)
	require.NoError(t, err)
	return ciphertext, attrs
}

// An encoded tenant key stored under the legacy type keeps resolving, and
// decrypts, encrypts, rotates and deletes, after the cached lookup.
func TestXKMSBackend_AnEncodedLegacyKeyStaysUsableAfterTheUpgrade(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	backend, err := NewXKMSBackend(&XKMSBackendConfig{BackendType: config.BackendTypeSoftware, Logger: &mockLogger{}})
	require.NoError(t, err)
	ctx := context.Background()
	const id = "tenant/acme/legacy"
	plaintext := []byte("legacy tenant secret")
	ct, attrs := seedEncodedLegacySymmetricKey(t, backend, id, "", 1, plaintext)

	_, err = backend.GetKeyMetadata(ctx, id)
	require.NoError(t, err)
	_, err = backend.GetKeyMetadata(ctx, id)
	require.NoError(t, err, "the cached lookup must still find the legacy key")

	got, err := backend.Decrypt(ctx, id, ct, nil)
	require.NoError(t, err)
	require.Equal(t, plaintext, got)

	ct2, err := backend.Encrypt(ctx, id, plaintext, nil)
	require.NoError(t, err)
	got, err = backend.Decrypt(ctx, id, ct2, nil)
	require.NoError(t, err)
	require.Equal(t, plaintext, got)

	_, err = backend.RotateKey(ctx, id)
	require.NoError(t, err)

	require.NoError(t, backend.DeleteKey(ctx, id))
	owned, err := backend.ownsXKMSKey(ctx, attrs.CN, backend.xkmsKeyIdentity(attrs), true)
	require.NoError(t, err)
	require.False(t, owned, "the legacy ownership record must be released")
}

// A rotated version of an encoded legacy key, stored under the legacy type
// with its version record, still decrypts.
func TestXKMSBackend_AnEncodedLegacyRotatedVersionStillDecrypts(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	backend, err := NewXKMSBackend(&XKMSBackendConfig{BackendType: config.BackendTypeSoftware, Logger: &mockLogger{}})
	require.NoError(t, err)
	ctx := context.Background()
	const id = "tenant/acme/rotated"
	plaintext := []byte("rotated tenant secret")
	seedEncodedLegacySymmetricKey(t, backend, id, "", 1, plaintext)
	ct2, _ := seedEncodedLegacySymmetricKey(t, backend, backend.buildVersionedKeyID(id, 2), id, 2, plaintext)

	got, err := backend.Decrypt(ctx, id, ct2, nil)
	require.NoError(t, err)
	require.Equal(t, plaintext, got)
}

// Deleting an encoded legacy key that is not cached releases its legacy
// ownership record, so the key no longer resolves.
func TestXKMSBackend_DeletingAnUncachedEncodedLegacyKeyReleasesItsRecord(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	backend, err := NewXKMSBackend(&XKMSBackendConfig{BackendType: config.BackendTypeSoftware, Logger: &mockLogger{}})
	require.NoError(t, err)
	ctx := context.Background()
	const id = "tenant/acme/gone"
	_, attrs := seedEncodedLegacySymmetricKey(t, backend, id, "", 1, []byte("gone"))

	require.NoError(t, backend.DeleteKey(ctx, id))
	owned, err := backend.ownsXKMSKey(ctx, attrs.CN, backend.xkmsKeyIdentity(attrs), true)
	require.NoError(t, err)
	require.False(t, owned, "the legacy ownership record must be released")
	_, err = backend.GetKeyMetadata(ctx, id)
	require.Error(t, err)
}

// A key stored before the upgrade, and the data it encrypted, stay usable
// after it: the backend finds the key under its old type, decrypts what it
// encrypted, encrypts new data with it and deletes it.
func TestXKMSBackend_ALegacyEncryptionTypedKeyStillDecryptsAfterTheUpgrade(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	backend, err := NewXKMSBackend(&XKMSBackendConfig{BackendType: config.BackendTypeSoftware, Logger: &mockLogger{}})
	require.NoError(t, err)
	ctx := context.Background()

	plaintext := []byte("encrypted before the upgrade")
	ciphertext := seedLegacySymmetricKey(t, backend, "legacy-key", 1, plaintext)

	meta, err := backend.GetKeyMetadata(ctx, "legacy-key")
	require.NoError(t, err, "a key stored under the legacy type must still be found")
	require.Equal(t, "AES-256-GCM", meta.Algorithm)

	decrypted, err := backend.Decrypt(ctx, "legacy-key", ciphertext, nil)
	require.NoError(t, err, "data encrypted before the upgrade must still decrypt")
	require.Equal(t, plaintext, decrypted)

	again, err := backend.Encrypt(ctx, "legacy-key", []byte("after"), nil)
	require.NoError(t, err)
	roundTrip, err := backend.Decrypt(ctx, "legacy-key", again, nil)
	require.NoError(t, err)
	require.Equal(t, []byte("after"), roundTrip)

	require.NoError(t, backend.DeleteKey(ctx, "legacy-key"))
	_, err = backend.GetKeyMetadata(ctx, "legacy-key")
	require.Error(t, err, "the deleted legacy key is still found")
}

// A version rotated in before the upgrade is stored under the legacy type too,
// and data it encrypted still decrypts.
func TestXKMSBackend_ALegacyRotatedVersionStillDecryptsAfterTheUpgrade(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	backend, err := NewXKMSBackend(&XKMSBackendConfig{BackendType: config.BackendTypeSoftware, Logger: &mockLogger{}})
	require.NoError(t, err)
	ctx := context.Background()

	seedLegacySymmetricKey(t, backend, "rotated-key", 1, []byte("v1"))
	plaintext := []byte("encrypted by version 2 before the upgrade")
	ciphertext := seedLegacySymmetricVersion(t, backend, "rotated-key", 2, plaintext)

	decrypted, err := backend.Decrypt(ctx, "rotated-key", ciphertext, nil)
	require.NoError(t, err, "data a legacy rotated version encrypted must still decrypt")
	require.Equal(t, plaintext, decrypted)
}

// TestXKMSBackend_AnUnclaimedLegacyKeyIsNeverTakenAsAVersion proves the legacy
// type does not loosen the version ownership rule: a literal key stored under
// legacySymmetricKeyType with a version's name but no record naming the
// parent is an independent key, so it never decrypts as the parent's version.
func TestXKMSBackend_AnUnclaimedLegacyKeyIsNeverTakenAsAVersion(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	backend, err := NewXKMSBackend(&XKMSBackendConfig{BackendType: config.BackendTypeSoftware, Logger: &mockLogger{}})
	require.NoError(t, err)
	ctx := context.Background()

	seedLegacySymmetricKey(t, backend, "parent-key", 1, []byte("v1"))
	ciphertext := seedLegacySymmetricKey(t, backend, backend.buildVersionedKeyID("parent-key", 2), 2, []byte("independent"))

	_, err = backend.Decrypt(ctx, "parent-key", ciphertext, nil)
	require.ErrorIs(t, err, ErrKeyNotFound, "an unclaimed legacy key must not serve as another key's version")
}

// A new key never shadows a legacy key of the same name: create and import
// are refused, as go-xkms refused a duplicate before the type changed, and
// the legacy key still decrypts what it encrypted.
func TestXKMSBackend_ANewKeyNeverShadowsALegacyKey(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	backend, err := NewXKMSBackend(&XKMSBackendConfig{BackendType: config.BackendTypeSoftware, Logger: &mockLogger{}})
	require.NoError(t, err)
	ctx := context.Background()

	plaintext := []byte("encrypted before the upgrade")
	ciphertext := seedLegacySymmetricKey(t, backend, "held-key", 1, plaintext)

	_, err = backend.CreateKey(ctx, &xkmssdk.KeyAttributes{CN: "held-key", SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM})
	require.ErrorIs(t, err, ErrKeyAlreadyExists, "create must not shadow the legacy key")
	_, err = backend.ImportKey(ctx, "held-key", make([]byte, 32), "AES-256-GCM", nil)
	require.ErrorIs(t, err, ErrKeyAlreadyExists, "import must not shadow the legacy key")

	decrypted, err := backend.Decrypt(ctx, "held-key", ciphertext, nil)
	require.NoError(t, err, "the legacy key must still decrypt its data")
	require.Equal(t, plaintext, decrypted)

	// A name the legacy type does not hold is still created.
	_, err = backend.CreateKey(ctx, &xkmssdk.KeyAttributes{CN: "fresh-key", SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM})
	require.NoError(t, err)
}

// A legacy lookup that fails is not an absence: create, import and rotation
// refuse rather than write a name the legacy type may hold. Once the lookup
// recovers the legacy key's data still decrypts through its name.
func TestXKMSBackend_AFailedLegacyLookupRefusesTheWrite(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	backend, err := NewXKMSBackend(&XKMSBackendConfig{BackendType: config.BackendTypeSoftware, Logger: &mockLogger{}})
	require.NoError(t, err)
	ctx := context.Background()

	// A name the legacy type does not hold is a confirmed absence.
	held, err := backend.holdsLegacySymmetricKey(ctx, "absent-key", "AES-256-GCM")
	require.NoError(t, err)
	require.False(t, held)

	plaintext := []byte("encrypted before the upgrade")
	ciphertext := seedLegacySymmetricKey(t, backend, "flaky-key", 1, plaintext)
	_, err = backend.CreateKey(ctx, &xkmssdk.KeyAttributes{CN: "rotating-key", SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM})
	require.NoError(t, err)

	// The fault is injected beneath pkg/xkms's classification, where go-xkms
	// returns it: a storage or permission failure is not an absence.
	orig := goXKMSGetSymmetricKey
	t.Cleanup(func() { goXKMSGetSymmetricKey = orig })
	for _, lookupFault := range []error{
		stderrors.New("storage unavailable"),
		fmt.Errorf("open key file: %w", os.ErrPermission),
	} {
		goXKMSGetSymmetricKey = func(ctx context.Context, keyRef string) (xkmssdk.SymmetricKey, error) {
			if strings.HasPrefix(keyRef, "software:encryption:") {
				return nil, lookupFault
			}
			return orig(ctx, keyRef)
		}

		_, err = backend.CreateKey(ctx, &xkmssdk.KeyAttributes{CN: "flaky-key", SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM})
		require.ErrorIs(t, err, ErrLegacyKeyLookup, "create must not write on a failed legacy lookup")
		require.ErrorIs(t, err, lookupFault)
		require.NotErrorIs(t, err, dbxkms.ErrKeyNotFound, "a failed lookup must not read as absence")
		_, err = backend.ImportKey(ctx, "flaky-key", make([]byte, 32), "AES-256-GCM", nil)
		require.ErrorIs(t, err, ErrLegacyKeyLookup, "import must not write on a failed legacy lookup")
		_, err = backend.RotateKey(ctx, "rotating-key")
		require.ErrorIs(t, err, ErrLegacyKeyLookup, "rotation must not pick a version on a failed legacy lookup")
	}

	// go-xkms's own not-found error is the one confirmed absence.
	goXKMSGetSymmetricKey = func(ctx context.Context, keyRef string) (xkmssdk.SymmetricKey, error) {
		if strings.HasPrefix(keyRef, "software:encryption:") {
			return nil, fmt.Errorf("lookup %s: %w", keyRef, xkmssdk.ErrBackendKeyNotFound)
		}
		return orig(ctx, keyRef)
	}
	held, err = backend.holdsLegacySymmetricKey(ctx, "flaky-key", "AES-256-GCM")
	require.NoError(t, err)
	require.False(t, held)

	goXKMSGetSymmetricKey = orig
	decrypted, err := backend.Decrypt(ctx, "flaky-key", ciphertext, nil)
	require.NoError(t, err, "the legacy key must still decrypt its data once the lookup recovers")
	require.Equal(t, plaintext, decrypted)
}

// Rotation moves past a version the legacy type holds instead of writing the
// same version under the current type, so data that version encrypted still
// decrypts.
func TestXKMSBackend_RotationNeverShadowsALegacyVersion(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	backend, err := NewXKMSBackend(&XKMSBackendConfig{BackendType: config.BackendTypeSoftware, Logger: &mockLogger{}})
	require.NoError(t, err)
	ctx := context.Background()

	seedLegacySymmetricKey(t, backend, "rotating-key", 1, []byte("v1"))
	plaintext := []byte("encrypted by legacy version 2")
	ciphertext := seedLegacySymmetricVersion(t, backend, "rotating-key", 2, plaintext)

	_, err = backend.GetKeyMetadata(ctx, "rotating-key")
	require.NoError(t, err)
	backend.mu.Lock()
	backend.metadata["rotating-key"].Version = 1
	backend.mu.Unlock()

	meta, err := backend.RotateKey(ctx, "rotating-key")
	require.NoError(t, err)
	require.Equal(t, 3, meta.Version, "rotation must skip the version the legacy type holds")

	decrypted, err := backend.Decrypt(ctx, "rotating-key", ciphertext, nil)
	require.NoError(t, err, "data legacy version 2 encrypted must still decrypt")
	require.Equal(t, plaintext, decrypted)
}
