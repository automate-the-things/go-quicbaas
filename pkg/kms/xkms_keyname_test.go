package kms

import (
	"context"
	"errors"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

func newKeyNameTestBackend(t *testing.T) *XKMSBackend {
	t.Helper()
	b, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType: config.BackendTypeSoftware,
		Logger:      &mockLogger{},
	})
	require.NoError(t, err)
	return b
}

func createKeyNameTestKey(t *testing.T, b *XKMSBackend, keyID string) {
	t.Helper()
	_, err := b.CreateKey(context.Background(), &xkmssdk.KeyAttributes{
		CN:                 keyID,
		StoreType:          xkmssdk.StoreType("software"),
		KeyType:            xkmssdk.KeyTypeEncryption,
		SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
	})
	require.NoError(t, err)
}

// TestXKMSBackend_VersionNameNotAKeyID rotates a key and checks that the name
// go-xkms stores its new version under (<key>_v2) is not addressable as a
// key ID, for a system key and for a tenant-scoped key, from the backend that
// rotated it and from a fresh backend with an empty metadata cache.
func TestXKMSBackend_VersionNameNotAKeyID(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	for _, keyID := range []string{"vn-sys-k", "tenant/vn-alice/k"} {
		t.Run(keyID, func(t *testing.T) {
			backend := newKeyNameTestBackend(t)
			createKeyNameTestKey(t, backend, keyID)
			_, err := backend.RotateKey(ctx, keyID)
			require.NoError(t, err)

			ciphertext, err := backend.Encrypt(ctx, keyID, []byte("p"), nil)
			require.NoError(t, err)

			version := keyID + "_v2"
			for name, b := range map[string]*XKMSBackend{"same": backend, "fresh": newKeyNameTestBackend(t)} {
				t.Run(name, func(t *testing.T) {
					_, err := b.Encrypt(ctx, version, []byte("p"), nil)
					require.ErrorIs(t, err, ErrKeyNotFound)
					_, err = b.Decrypt(ctx, version, ciphertext, nil)
					require.ErrorIs(t, err, ErrKeyNotFound)
					_, err = b.GetKeyMetadata(ctx, version)
					require.ErrorIs(t, err, ErrKeyNotFound)
					_, err = b.RotateKey(ctx, version)
					require.ErrorIs(t, err, ErrKeyNotFound)
					require.ErrorIs(t, b.DisableKey(ctx, version), ErrKeyNotFound)
					require.ErrorIs(t, b.EnableKey(ctx, version), ErrKeyNotFound)
					require.ErrorIs(t, b.DeleteKey(ctx, version), ErrKeyNotFound)
				})
			}

			_, err = backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
				CN:                 version,
				StoreType:          xkmssdk.StoreType("software"),
				KeyType:            xkmssdk.KeyTypeEncryption,
				SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
			})
			require.ErrorIs(t, err, ErrInvalidKeyID)

			plaintext, err := backend.Decrypt(ctx, keyID, ciphertext, nil)
			require.NoError(t, err)
			assert.Equal(t, []byte("p"), plaintext)
		})
	}
}

// TestXKMSBackend_VersionLikeNameWithoutBaseIsAKey checks that a key whose ID
// ends _v<digits> but whose base does not exist is an ordinary key.
func TestXKMSBackend_VersionLikeNameWithoutBaseIsAKey(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	backend := newKeyNameTestBackend(t)
	const keyID = "vn-x_v2"
	createKeyNameTestKey(t, backend, keyID)

	ciphertext, err := backend.Encrypt(ctx, keyID, []byte("p"), nil)
	require.NoError(t, err)
	plaintext, err := backend.Decrypt(ctx, keyID, ciphertext, nil)
	require.NoError(t, err)
	assert.Equal(t, []byte("p"), plaintext)

	_, err = backend.RotateKey(ctx, keyID)
	require.NoError(t, err)
	_, err = newKeyNameTestBackend(t).GetKeyMetadata(ctx, keyID)
	require.NoError(t, err)
	require.NoError(t, backend.DeleteKey(ctx, keyID))
}

// TestXKMSBackend_VersionNameLookupErrorFailsClosed checks that a metadata
// lookup of the base that fails with an error other than ErrKeyNotFound makes
// refuseVersionName return that error, not treat keyID as an ordinary key.
func TestXKMSBackend_VersionNameLookupErrorFailsClosed(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()

	backend := newKeyNameTestBackend(t)
	// With xkms reset, every metadata lookup fails with ErrBackendNotReady.
	dbxkms.Reset()

	err := backend.refuseVersionName(context.Background(), "vn-fc_v2")
	require.ErrorIs(t, err, ErrBackendNotReady)
	assert.NotErrorIs(t, err, ErrKeyNotFound)
}

func TestVersionNameBase(t *testing.T) {
	tests := []struct {
		keyID string
		base  string
		ok    bool
	}{
		{"k_v2", "k", true},
		{"t/a/k_v10", "t/a/k", true},
		{"k_v", "", false},
		{"k_vx", "", false},
		{"k_v2a", "", false},
		{"_v2", "", false},
		{"t/_v2", "", false},
		{"k", "", false},
	}
	for _, tc := range tests {
		base, ok := versionNameBase(tc.keyID)
		assert.Equal(t, tc.ok, ok, tc.keyID)
		assert.Equal(t, tc.base, base, tc.keyID)
	}
}

// TestXKMSBackend_LegacyQBTNames checks that "/"-free system keys whose names
// start with the encoded-name prefix stay usable under their own names, that
// a system ID equal to the encoding of a tenant-scoped ID is refused, and
// that tenant keys still round-trip through ListKeys.
func TestXKMSBackend_LegacyQBTNames(t *testing.T) {
	ctx := context.Background()
	// Fresh nodes resolve tenant keys through main's key-name store.
	store := newKeyNameGuardXKMS(t)
	newBackend := func() *XKMSBackend { return newOwnerTestBackend(t, ctx, store) }

	listed := func(b *XKMSBackend) []string {
		keys, _, err := b.ListKeys(ctx, "", 0)
		require.NoError(t, err)
		ids := make([]string, 0, len(keys))
		for _, k := range keys {
			ids = append(ids, k.KeyID)
		}
		return ids
	}

	backend := newBackend()
	const tenantKey = "t1/legacy-k"
	createKeyNameTestKey(t, backend, tenantKey)

	for _, keyID := range []string{"qbt.legacy", "qbt.6162"} {
		t.Run(keyID, func(t *testing.T) {
			createKeyNameTestKey(t, backend, keyID)
			ciphertext, err := backend.Encrypt(ctx, keyID, []byte("p"), nil)
			require.NoError(t, err)

			fresh := newBackend()
			assert.Contains(t, listed(fresh), keyID)
			plaintext, err := fresh.Decrypt(ctx, keyID, ciphertext, nil)
			require.NoError(t, err)
			assert.Equal(t, []byte("p"), plaintext)

			require.NoError(t, backend.DeleteKey(ctx, keyID))
			assert.NotContains(t, listed(newBackend()), keyID)
		})
	}

	encoded := xkmsKeyName("t1/k")
	_, err := backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
		CN:                 encoded,
		StoreType:          xkmssdk.StoreType("software"),
		KeyType:            xkmssdk.KeyTypeEncryption,
		SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
	})
	require.ErrorIs(t, err, ErrReservedKeyName)

	keys, _, err := newBackend().ListKeys(ctx, "t1/", 0)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.Equal(t, tenantKey, keys[0].KeyID)
	require.NoError(t, backend.DeleteKey(ctx, tenantKey))
}

// Deleting a rotated key deletes its version keys too: none is left behind
// to surface as an ordinary key once the base is gone.
func TestXKMSBackend_DeleteKeyDeletesVersions(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	backend := newKeyNameTestBackend(t)
	const keyID = "dv-k"
	createKeyNameTestKey(t, backend, keyID)

	_, err := backend.RotateKey(ctx, keyID)
	require.NoError(t, err)
	// A ciphertext under the version-2 key, relabelled as version 1 so that
	// a Decrypt on a key named keyID_v2 uses that key's own material.
	ciphertext, err := backend.Encrypt(ctx, keyID, []byte("p"), nil)
	require.NoError(t, err)
	encrypted, err := backend.deserializeEncryptedData(ciphertext)
	require.NoError(t, err)
	encrypted.Metadata[keyVersionMetadataKey] = []byte("1")
	oldV2Ciphertext, err := backend.serializeEncryptedData(encrypted)
	require.NoError(t, err)

	_, err = backend.RotateKey(ctx, keyID)
	require.NoError(t, err)
	require.NoError(t, backend.DeleteKey(ctx, keyID))

	for _, versionID := range []string{keyID + "_v2", keyID + "_v3"} {
		_, err = backend.GetKeyMetadata(ctx, versionID)
		assert.ErrorIs(t, err, ErrKeyNotFound, versionID)
		_, err = backend.Encrypt(ctx, versionID, []byte("p"), nil)
		assert.ErrorIs(t, err, ErrKeyNotFound, versionID)
		_, err = backend.Decrypt(ctx, versionID, ciphertext, nil)
		assert.ErrorIs(t, err, ErrKeyNotFound, versionID)
	}

	createKeyNameTestKey(t, backend, keyID+"_v2")
	_, err = backend.Decrypt(ctx, keyID+"_v2", oldV2Ciphertext, nil)
	assert.Error(t, err, "a fresh key must not carry the deleted version's material")
	require.NoError(t, backend.DeleteKey(ctx, keyID+"_v2"))
}

// assertKeyRoundTrips checks that Encrypt then Decrypt on keyID still works.
func assertKeyRoundTrips(t *testing.T, b *XKMSBackend, keyID string) {
	t.Helper()
	ctx := context.Background()
	ciphertext, err := b.Encrypt(ctx, keyID, []byte("p"), nil)
	require.NoError(t, err)
	plaintext, err := b.Decrypt(ctx, keyID, ciphertext, nil)
	require.NoError(t, err)
	assert.Equal(t, []byte("p"), plaintext)
}

func TestXKMSBackend_DecryptRefusesNonpositiveKeyVersion(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	backend := newKeyNameTestBackend(t)
	createKeyNameTestKey(t, backend, "nv-k")
	createKeyNameTestKey(t, backend, "nv-k_v-1")

	ciphertext, err := backend.Encrypt(ctx, "nv-k_v-1", []byte("p"), nil)
	require.NoError(t, err)

	for _, kv := range []string{"-1", "0", "+1"} {
		t.Run("kv "+kv, func(t *testing.T) {
			encrypted, err := backend.deserializeEncryptedData(ciphertext)
			require.NoError(t, err)
			encrypted.Metadata[keyVersionMetadataKey] = []byte(kv)
			relabelled, err := backend.serializeEncryptedData(encrypted)
			require.NoError(t, err)

			_, err = backend.Decrypt(ctx, "nv-k", relabelled, nil)
			require.ErrorIs(t, err, ErrInvalidCiphertextKeyVersion)
		})
	}
}

// createRawKeyNameTestKey stores keyID without CreateKey's name checks, the
// way a key could be created before version names were refused.
func createRawKeyNameTestKey(t *testing.T, b *XKMSBackend, keyID string) {
	t.Helper()
	attrs := b.xkmsKeyAttributes(keyID, "AES-256-GCM")
	_, err := dbxkms.GenerateSymmetricKey(context.Background(), string(config.BackendTypeSoftware), attrs)
	require.NoError(t, err)
}

func TestXKMSBackend_LegacySuffixKeyIsNotAVersion(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	backend := newKeyNameTestBackend(t)
	createKeyNameTestKey(t, backend, "lg-report_v2026")
	legacyBlob, err := backend.Encrypt(ctx, "lg-report_v2026", []byte("legacy"), nil)
	require.NoError(t, err)
	createRawKeyNameTestKey(t, backend, "lg-report")

	fresh := newKeyNameTestBackend(t)
	meta, err := fresh.GetKeyMetadata(ctx, "lg-report")
	require.NoError(t, err)
	require.Equal(t, 1, meta.Version)

	plaintext, err := fresh.Decrypt(ctx, "lg-report_v2026", legacyBlob, nil)
	require.NoError(t, err, "an independent key outside base's rotated run stays readable")
	require.Equal(t, []byte("legacy"), plaintext)
	assertKeyRoundTrips(t, fresh, "lg-report_v2026")

	baseBlob, err := fresh.Encrypt(ctx, "lg-report", []byte("p"), nil)
	require.NoError(t, err)
	encrypted, err := fresh.deserializeEncryptedData(baseBlob)
	require.NoError(t, err)
	encrypted.Metadata[keyVersionMetadataKey] = []byte("2026")
	relabelled, err := fresh.serializeEncryptedData(encrypted)
	require.NoError(t, err)
	_, err = fresh.Decrypt(ctx, "lg-report", relabelled, nil)
	require.ErrorIs(t, err, ErrInvalidCiphertextKeyVersion)

	require.NoError(t, fresh.DeleteKey(ctx, "lg-report"))
	plaintext, err = newKeyNameTestBackend(t).Decrypt(ctx, "lg-report_v2026", legacyBlob, nil)
	require.NoError(t, err, "deleting the base keeps an independent key")
	require.Equal(t, []byte("legacy"), plaintext)

	t.Run("rotate does not adopt", func(t *testing.T) {
		b := newKeyNameTestBackend(t)
		createKeyNameTestKey(t, b, "lg-adopt_v3")
		adoptBlob, err := b.Encrypt(ctx, "lg-adopt_v3", []byte("adopt"), nil)
		require.NoError(t, err)
		createRawKeyNameTestKey(t, b, "lg-adopt")
		_, err = b.GetKeyMetadata(ctx, "lg-adopt")
		require.NoError(t, err)

		_, err = b.RotateKey(ctx, "lg-adopt")
		require.ErrorIs(t, err, ErrVersionNameTaken)

		stored, err := b.listStoredKeyIDs(ctx, "lg-adopt_v")
		require.NoError(t, err)
		require.NotContains(t, stored, "lg-adopt_v2")

		plaintext, err := newKeyNameTestBackend(t).Decrypt(ctx, "lg-adopt_v3", adoptBlob, nil)
		require.NoError(t, err)
		require.Equal(t, []byte("adopt"), plaintext)
	})
}

func TestXKMSBackend_CreateKeyRefusesHidingName(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	backend := newKeyNameTestBackend(t)
	createKeyNameTestKey(t, backend, "report_v2026")

	_, err := backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
		CN:                 "report",
		StoreType:          xkmssdk.StoreType("software"),
		KeyType:            xkmssdk.KeyTypeEncryption,
		SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
	})
	require.ErrorIs(t, err, ErrInvalidKeyID)
	assert.Contains(t, err.Error(), "report_v2026")

	assertKeyRoundTrips(t, backend, "report_v2026")
	require.NoError(t, backend.DeleteKey(ctx, "report_v2026"))
}

func TestXKMSBackend_ImportKeyRefusesHidingName(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	backend := newKeyNameTestBackend(t)
	createKeyNameTestKey(t, backend, "report_v2026")

	_, err := backend.ImportKey(ctx, "report", make([]byte, 32), "AES-256-GCM", nil)
	require.ErrorIs(t, err, ErrInvalidKeyID)
	assert.Contains(t, err.Error(), "report_v2026")

	assertKeyRoundTrips(t, backend, "report_v2026")
	require.NoError(t, backend.DeleteKey(ctx, "report_v2026"))
}

func TestXKMSBackend_CreateKeyAfterDeletingRotatedKey(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	backend := newKeyNameTestBackend(t)
	createKeyNameTestKey(t, backend, "report")
	_, err := backend.RotateKey(ctx, "report")
	require.NoError(t, err)
	require.NoError(t, backend.DeleteKey(ctx, "report"))

	createKeyNameTestKey(t, backend, "report")
	assertKeyRoundTrips(t, backend, "report")
	require.NoError(t, backend.DeleteKey(ctx, "report"))
}

func TestXKMSBackend_CreateExistingRotatedKeyKeepsError(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	backend := newKeyNameTestBackend(t)
	createKeyNameTestKey(t, backend, "report")
	_, err := backend.RotateKey(ctx, "report")
	require.NoError(t, err)

	_, err = backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
		CN:                 "report",
		StoreType:          xkmssdk.StoreType("software"),
		KeyType:            xkmssdk.KeyTypeEncryption,
		SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
	})
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrInvalidKeyID)
	require.NoError(t, backend.DeleteKey(ctx, "report"))
}

// failXKMSListing makes go-xkms's key listing fail until the test ends.
func failXKMSListing(t *testing.T, listErr error) {
	t.Helper()
	orig := listXKMSKeys
	listXKMSKeys = func(context.Context, ...string) ([]*xkmssdk.KeyAttributes, error) {
		return nil, listErr
	}
	t.Cleanup(func() { listXKMSKeys = orig })
}

func TestXKMSBackend_HidingNameCheckFailsClosedOnListingError(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	createKeyNameTestKey(t, newKeyNameTestBackend(t), "report_v2026")

	// A restarted node: its cache is empty, so only the stored listing can see report_v2026.
	restarted := newKeyNameTestBackend(t)
	listErr := errors.New("xkms: listing unavailable")
	orig := listXKMSKeys
	failXKMSListing(t, listErr)

	_, err := restarted.CreateKey(ctx, &xkmssdk.KeyAttributes{
		CN:                 "report",
		StoreType:          xkmssdk.StoreType("software"),
		KeyType:            xkmssdk.KeyTypeEncryption,
		SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
	})
	require.ErrorIs(t, err, listErr)

	listXKMSKeys = orig
	assertKeyRoundTrips(t, restarted, "report_v2026")
	require.NoError(t, restarted.DeleteKey(ctx, "report_v2026"))
}

func TestXKMSBackend_RestartedNodeEncryptsUnderCurrentVersion(t *testing.T) {
	for _, keyID := range []string{"rv-sys-k", "tenant/rv-alice/k"} {
		t.Run(keyID, func(t *testing.T) {
			ctx := context.Background()
			// A tenant key resolves after a restart through its recorded
			// owner: both nodes share main's key-name store.
			store := newKeyNameGuardXKMS(t)

			original := newOwnerTestBackend(t, ctx, store)
			createKeyNameTestKey(t, original, keyID)
			_, err := original.RotateKey(ctx, keyID)
			require.NoError(t, err)
			meta, err := original.RotateKey(ctx, keyID)
			require.NoError(t, err)
			require.Equal(t, 3, int(meta.Version))

			restarted := newOwnerTestBackend(t, ctx, store)
			meta, err = restarted.GetKeyMetadata(ctx, keyID)
			require.NoError(t, err)
			assert.Equal(t, 3, int(meta.Version))

			ciphertext, err := restarted.Encrypt(ctx, keyID, []byte("p"), nil)
			require.NoError(t, err)
			version, err := CiphertextKeyVersion(ciphertext)
			require.NoError(t, err)
			assert.Equal(t, uint64(3), version)

			for _, b := range []*XKMSBackend{original, restarted} {
				plaintext, err := b.Decrypt(ctx, keyID, ciphertext, nil)
				require.NoError(t, err)
				assert.Equal(t, []byte("p"), plaintext)
			}

			meta, err = restarted.RotateKey(ctx, keyID)
			require.NoError(t, err)
			assert.Equal(t, 4, int(meta.Version))

			require.NoError(t, restarted.DeleteKey(ctx, keyID))
		})
	}
}

func TestXKMSBackend_VersionRecoveryFailsClosedOnListingError(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()
	ctx := context.Background()

	original := newKeyNameTestBackend(t)
	createKeyNameTestKey(t, original, "rv-closed-k")
	_, err := original.RotateKey(ctx, "rv-closed-k")
	require.NoError(t, err)

	restarted := newKeyNameTestBackend(t)
	listErr := errors.New("xkms: listing unavailable")
	failXKMSListing(t, listErr)

	_, err = restarted.GetKeyMetadata(ctx, "rv-closed-k")
	require.ErrorIs(t, err, listErr)
	_, err = restarted.Encrypt(ctx, "rv-closed-k", []byte("p"), nil)
	require.Error(t, err)
}

// TestXKMSBackend_DeleteRotatedKeyRetryAfterPartialFailure: a DeleteKey that
// fails part-way through a rotated key's versions leaves the key usable, and
// a retry deletes every version and the base, so no version outlives it.
func TestXKMSBackend_DeleteRotatedKeyRetryAfterPartialFailure(t *testing.T) {
	for _, keyID := range []string{"del-sys-k", "tenant/del-alice/k"} {
		t.Run(keyID, func(t *testing.T) {
			cleanup := initXKMSForTest(t)
			defer cleanup()
			ctx := context.Background()

			backend := newKeyNameTestBackend(t)
			createKeyNameTestKey(t, backend, keyID)
			for i := 0; i < 2; i++ {
				_, err := backend.RotateKey(ctx, keyID)
				require.NoError(t, err)
			}

			v3Name := xkmsKeyName(keyID + "_v3")
			orig := deleteXKMSKey
			t.Cleanup(func() { deleteXKMSKey = orig })
			failed := false
			deleteXKMSKey = func(ctx context.Context, attrs *xkmssdk.KeyAttributes) error {
				if !failed && attrs != nil && attrs.CN == v3Name {
					failed = true
					return errors.New("xkms: storage unavailable")
				}
				return orig(ctx, attrs)
			}

			require.Error(t, backend.DeleteKey(ctx, keyID))
			assertKeyRoundTrips(t, backend, keyID)

			deleteXKMSKey = orig
			require.NoError(t, backend.DeleteKey(ctx, keyID))

			left, err := newKeyNameTestBackend(t).listStoredKeyIDs(ctx, keyID)
			require.NoError(t, err)
			assert.Empty(t, left, "a retried DeleteKey leaves no version behind")
		})
	}

	t.Run("gap", func(t *testing.T) {
		cleanup := initXKMSForTest(t)
		defer cleanup()
		ctx := context.Background()
		const keyID = "del-gap-k"

		backend := newKeyNameTestBackend(t)
		createKeyNameTestKey(t, backend, keyID)
		for i := 0; i < 2; i++ {
			_, err := backend.RotateKey(ctx, keyID)
			require.NoError(t, err)
		}
		meta, err := backend.GetKeyMetadata(ctx, keyID)
		require.NoError(t, err)
		attrs := backend.xkmsKeyAttributes(keyID+"_v2", meta.Algorithm)
		require.NoError(t, deleteXKMSKey(ctx, attrs))

		require.NoError(t, backend.DeleteKey(ctx, keyID))
		left, err := newKeyNameTestBackend(t).listStoredKeyIDs(ctx, keyID)
		require.NoError(t, err)
		assert.Equal(t, map[string]struct{}{keyID + "_v3": {}}, left,
			"a version stranded above a gap is outside the contiguous run and is kept as an ordinary key")

		v3Attrs := backend.xkmsKeyAttributes(keyID+"_v3", meta.Algorithm)
		require.NoError(t, deleteXKMSKey(ctx, v3Attrs))
	})
}
