package kms

import (
	"context"
	"crypto"
	"crypto/elliptic"
	"crypto/fips140"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"errors"
	"sync"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

func TestXKMSBackend_SignPSS_Software(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()

	backend, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType: config.BackendTypeSoftware,
		Logger:      &mockLogger{},
	})
	require.NoError(t, err)

	ctx := context.Background()
	rsaID := "pss-rsa-2048"
	_, err = backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
		CN:            rsaID,
		KeyType:       xkmssdk.KeyTypeSigning,
		KeyAlgorithm:  x509.RSA,
		RSAAttributes: &xkmssdk.RSAAttributes{KeySize: 2048},
	})
	require.NoError(t, err)

	der, err := backend.ExportPublicKey(ctx, rsaID)
	require.NoError(t, err)
	parsed, err := x509.ParsePKIXPublicKey(der)
	require.NoError(t, err)
	pub, ok := parsed.(*rsa.PublicKey)
	require.True(t, ok, "expected an RSA public key, got %T", parsed)

	sum := sha256.Sum256([]byte("rsa-pss message"))
	digest := sum[:]

	t.Run("salt 0 equals hash length", func(t *testing.T) {
		sig, _, err := backend.SignPSS(ctx, rsaID, digest, crypto.SHA256, 0)
		require.NoError(t, err)
		require.NoError(t, rsa.VerifyPSS(pub, crypto.SHA256, digest, sig,
			&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256}))
	})

	t.Run("explicit salt 32", func(t *testing.T) {
		sig, _, err := backend.SignPSS(ctx, rsaID, digest, crypto.SHA256, 32)
		require.NoError(t, err)
		require.NoError(t, rsa.VerifyPSS(pub, crypto.SHA256, digest, sig,
			&rsa.PSSOptions{SaltLength: 32, Hash: crypto.SHA256}))
	})

	t.Run("Sign stays PKCS1v15", func(t *testing.T) {
		sig, err := backend.Sign(ctx, rsaID, digest, "SHA256")
		require.NoError(t, err)
		require.NoError(t, rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest, sig))
	})

	t.Run("ECDSA key refuses PSS", func(t *testing.T) {
		ecID := "pss-ecdsa-p256"
		_, err := backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
			CN:            ecID,
			KeyType:       xkmssdk.KeyTypeSigning,
			KeyAlgorithm:  x509.ECDSA,
			ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
		})
		require.NoError(t, err)

		_, _, err = backend.SignPSS(ctx, ecID, digest, crypto.SHA256, 0)
		require.Error(t, err)
		assert.True(t, errors.Is(err, ErrPSSNotSupported), "got %v", err)
	})
}

// TestXKMSBackend_SignPSS_RefusesUnverifiedBackends proves backends that drop
// the PSS padding or the salt length are refused before any signing.
func TestXKMSBackend_SignPSS_RefusesUnverifiedBackends(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()

	unverified := []config.BackendType{
		config.BackendTypeTPM2,
		config.BackendTypeAWSKMS,
		config.BackendTypeGCPKMS,
		config.BackendTypeAzureKV,
		config.BackendTypeVault,
		config.BackendTypePKCS11,
	}

	for _, bt := range unverified {
		t.Run(string(bt), func(t *testing.T) {
			backend, err := NewXKMSBackend(&XKMSBackendConfig{BackendType: bt, Logger: &mockLogger{}})
			require.NoError(t, err)
			// The key is resolved before the backend's PSS support is
			// checked, so a missing key fails its lookup on every backend
			// instead of being reported as unsupported. (These backends are
			// not registered in the test keystore, so the lookup fails as
			// a metadata error; the software backend case below and
			// TestKMSService_SignPSS_ErrorCodes check ErrKeyNotFound.)
			sig, _, err := backend.SignPSS(context.Background(), "k", make([]byte, 32), crypto.SHA256, 0)
			require.Error(t, err)
			assert.Nil(t, sig)
			var metaErr *api.KeyMetadataRetrievalError
			assert.True(t, errors.As(err, &metaErr), "got %v", err)
			assert.False(t, errors.Is(err, ErrPSSNotSupported), "got %v", err)
		})
	}

	t.Run("existing RSA key on unverified backend", func(t *testing.T) {
		ctx := context.Background()
		backend, err := NewXKMSBackend(&XKMSBackendConfig{
			BackendType: config.BackendTypeSoftware,
			Logger:      &mockLogger{},
		})
		require.NoError(t, err)
		rsaID := "pss-unverified-rsa"
		_, err = backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
			CN:            rsaID,
			KeyType:       xkmssdk.KeyTypeSigning,
			KeyAlgorithm:  x509.RSA,
			RSAAttributes: &xkmssdk.RSAAttributes{KeySize: 2048},
		})
		require.NoError(t, err)

		for _, bt := range unverified {
			backend.backendType = bt
			sig, _, err := backend.SignPSS(ctx, rsaID, make([]byte, 32), crypto.SHA256, 0)
			require.Error(t, err, string(bt))
			assert.Nil(t, sig, string(bt))
			assert.True(t, errors.Is(err, ErrPSSNotSupported), "%s: got %v", bt, err)
		}
	})

	t.Run("missing key on software backend", func(t *testing.T) {
		backend, err := NewXKMSBackend(&XKMSBackendConfig{
			BackendType: config.BackendTypeSoftware,
			Logger:      &mockLogger{},
		})
		require.NoError(t, err)
		sig, _, err := backend.SignPSS(context.Background(), "k", make([]byte, 32), crypto.SHA256, 0)
		require.Error(t, err)
		assert.Nil(t, sig)
		assert.True(t, errors.Is(err, ErrKeyNotFound), "got %v", err)
	})

	t.Run("supported list", func(t *testing.T) {
		assert.True(t, pssBackendSupported(config.BackendTypeSoftware))
		assert.False(t, pssBackendSupported(config.BackendTypePKCS11))
		for _, bt := range unverified {
			assert.False(t, pssBackendSupported(bt), string(bt))
		}
	})
}

// TestKMSService_SignPSS_ErrorCodes checks that KMSService.SignPSS reports a
// missing key as not found and a key that cannot sign PSS as invalid input.
func TestKMSService_SignPSS_ErrorCodes(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()

	backend, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType: config.BackendTypeSoftware,
		Logger:      &mockLogger{},
	})
	require.NoError(t, err)
	svc, err := NewKMSService(&KMSServiceOptions{Registry: registryWithBackend(backend)})
	require.NoError(t, err)
	defer svc.Close()

	ctx := context.Background()
	digest := make([]byte, 32)

	t.Run("missing key is not found", func(t *testing.T) {
		sig, _, err := svc.SignPSS(ctx, "pss-svc-missing", digest, crypto.SHA256, 0)
		require.Error(t, err)
		assert.Nil(t, sig)
		var qbErr *dberrors.QBError
		require.True(t, errors.As(err, &qbErr), "got %T", err)
		assert.Equal(t, dberrors.ErrNotFound, qbErr.Code, "got %v", err)
	})

	t.Run("ECDSA key is invalid input", func(t *testing.T) {
		ecID := "pss-svc-ecdsa"
		_, err := backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
			CN:            ecID,
			KeyType:       xkmssdk.KeyTypeSigning,
			KeyAlgorithm:  x509.ECDSA,
			ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
		})
		require.NoError(t, err)

		sig, _, err := svc.SignPSS(ctx, ecID, digest, crypto.SHA256, 0)
		require.Error(t, err)
		assert.Nil(t, sig)
		var qbErr *dberrors.QBError
		require.True(t, errors.As(err, &qbErr), "got %T", err)
		assert.Equal(t, dberrors.ErrInvalidInput, qbErr.Code, "got %v", err)
	})
}

// TestXKMSBackend_SignPSS_RefusesNonRSAAndUnownedKeys proves SignPSS signs
// only with an RSA key this backend owns: a symmetric or ECDSA key is refused
// as not supported, and an RSA key without its ownership record is refused,
// before any signer is looked up.
func TestXKMSBackend_SignPSS_RefusesNonRSAAndUnownedKeys(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()

	backend, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType: config.BackendTypeSoftware,
		Logger:      &mockLogger{},
	})
	require.NoError(t, err)

	ctx := context.Background()
	sum := sha256.Sum256([]byte("rsa-pss ownership"))
	digest := sum[:]

	t.Run("AES-256 key refuses PSS", func(t *testing.T) {
		aesID := "pss-aes-256"
		_, err := backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
			CN:                 aesID,
			SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
			KeyType:            xkmssdk.KeyTypeEncryption,
		})
		require.NoError(t, err)

		sig, _, err := backend.SignPSS(ctx, aesID, digest, crypto.SHA256, 0)
		require.Error(t, err)
		assert.Nil(t, sig)
		assert.True(t, errors.Is(err, ErrPSSNotSupported), "got %v", err)
	})

	t.Run("ECDSA key refuses PSS", func(t *testing.T) {
		ecID := "pss-own-ecdsa-p256"
		_, err := backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
			CN:            ecID,
			KeyType:       xkmssdk.KeyTypeSigning,
			KeyAlgorithm:  x509.ECDSA,
			ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
		})
		require.NoError(t, err)

		sig, _, err := backend.SignPSS(ctx, ecID, digest, crypto.SHA256, 0)
		require.Error(t, err)
		assert.Nil(t, sig)
		assert.True(t, errors.Is(err, ErrPSSNotSupported), "got %v", err)
	})

	t.Run("RSA key without ownership record is refused", func(t *testing.T) {
		store := newKeyNameGuardXKMS(t)
		kb := newOwnerTestBackend(t, ctx, store)
		rsaID := "tenant/acme/pss-unowned"
		_, err := kb.CreateKey(ctx, kb.algorithmToKeyAttributes(rsaID, AlgRSA2048))
		require.NoError(t, err)

		released, err := kb.releaseXKMSKey(ctx, kb.xkmsKeyAttributes(rsaID, AlgRSA2048))
		require.NoError(t, err)
		require.True(t, released, "ownership record must exist before release")

		sig, _, err := kb.SignPSS(ctx, rsaID, digest, crypto.SHA256, 0)
		require.Error(t, err)
		assert.Nil(t, sig)
	})
}

// TestXKMSBackend_SignPSS_SignsCurrentVersion proves a PSS signature after a
// rotation comes from the newest key version and reports that version.
func TestXKMSBackend_SignPSS_SignsCurrentVersionAfterRotate(t *testing.T) {
	ctx := context.Background()
	store := newKeyNameGuardXKMS(t)
	kb := newOwnerTestBackend(t, ctx, store)
	id := "tenant/acme/pss-rotated"
	_, err := kb.CreateKey(ctx, kb.algorithmToKeyAttributes(id, AlgRSA2048))
	require.NoError(t, err)

	opts := &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256}
	exported := func(version int) *rsa.PublicKey {
		t.Helper()
		der, err := kb.ExportPublicKeyVersion(ctx, id, version)
		require.NoError(t, err)
		parsed, err := x509.ParsePKIXPublicKey(der)
		require.NoError(t, err)
		pub, ok := parsed.(*rsa.PublicKey)
		require.True(t, ok)
		return pub
	}

	sum1 := sha256.Sum256([]byte("pss before rotation"))
	sig1, version, err := kb.SignPSS(ctx, id, sum1[:], crypto.SHA256, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, version)

	_, err = kb.RotateKey(ctx, id)
	require.NoError(t, err)

	sum2 := sha256.Sum256([]byte("pss after rotation"))
	sig2, version, err := kb.SignPSS(ctx, id, sum2[:], crypto.SHA256, 0)
	require.NoError(t, err)
	assert.Equal(t, 2, version, "PSS signs the key's current version")

	v2 := exported(2)
	require.NoError(t, rsa.VerifyPSS(v2, crypto.SHA256, sum2[:], sig2, opts),
		"the version 2 signature must verify with version 2's public key")

	v1 := exported(1)
	require.NoError(t, rsa.VerifyPSS(v1, crypto.SHA256, sum1[:], sig1, opts),
		"the version 1 signature must still verify with version 1's public key")
	require.Error(t, rsa.VerifyPSS(v1, crypto.SHA256, sum2[:], sig2, opts),
		"the version 2 signature must not verify with version 1's public key")

	der1, err := kb.ExportPublicKeyVersion(ctx, id, 1)
	require.NoError(t, err)
	base, err := kb.ExportPublicKey(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, base, der1, "version 1 is the base key")

	_, err = kb.ExportPublicKeyVersion(ctx, id, 3)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrKeyNotFound), "got %v", err)
}

// A key read with no cached metadata (as after a restart) signs PSS with its
// last rotated version, which the backend recovers from the claimed versions.
func TestXKMSBackend_GetKeyMetadata_RecoversRotatedVersion(t *testing.T) {
	ctx := context.Background()
	store := newKeyNameGuardXKMS(t)
	kb := newOwnerTestBackend(t, ctx, store)
	id := "tenant/acme/pss-recovered"
	_, err := kb.CreateKey(ctx, kb.algorithmToKeyAttributes(id, AlgRSA2048))
	require.NoError(t, err)
	_, err = kb.RotateKey(ctx, id)
	require.NoError(t, err)
	_, err = kb.RotateKey(ctx, id)
	require.NoError(t, err)

	kb.mu.Lock()
	delete(kb.metadata, id)
	kb.mu.Unlock()

	meta, err := kb.GetKeyMetadata(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, 3, meta.Version, "the cold read recovers the rotated version")

	sum := sha256.Sum256([]byte("pss after restart"))
	sig, version, err := kb.SignPSS(ctx, id, sum[:], crypto.SHA256, 0)
	require.NoError(t, err)
	assert.Equal(t, 3, version, "PSS signs the recovered current version")

	der, err := kb.ExportPublicKeyVersion(ctx, id, 3)
	require.NoError(t, err)
	parsed, err := x509.ParsePKIXPublicKey(der)
	require.NoError(t, err)
	pub, ok := parsed.(*rsa.PublicKey)
	require.True(t, ok)
	require.NoError(t, rsa.VerifyPSS(pub, crypto.SHA256, sum[:], sig,
		&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256}))

	// The returned metadata is a snapshot: changing it leaves the cache alone.
	meta.Version = 99
	again, err := kb.GetKeyMetadata(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, 3, again.Version)
}

// TestXKMSBackend_DeleteKey_DeletesRotatedVersions: deleting a key deletes
// its rotated versions and their records, so a key recreated under the same
// name starts at version 1 after a cold read and never signs with the
// deleted key's material. Both an encoded and a literal key name are covered.
func TestXKMSBackend_DeleteKey_DeletesRotatedVersions(t *testing.T) {
	for _, id := range []string{"tenant/acme/pss-recreated", "recreated"} {
		t.Run(id, func(t *testing.T) {
			ctx := context.Background()
			store := newKeyNameGuardXKMS(t)
			kb := newOwnerTestBackend(t, ctx, store)

			_, err := kb.CreateKey(ctx, kb.algorithmToKeyAttributes(id, AlgRSA2048))
			require.NoError(t, err)
			_, err = kb.RotateKey(ctx, id)
			require.NoError(t, err)
			_, err = kb.RotateKey(ctx, id)
			require.NoError(t, err)
			require.NoError(t, kb.DeleteKey(ctx, id))

			_, err = kb.CreateKey(ctx, kb.algorithmToKeyAttributes(id, AlgRSA2048))
			require.NoError(t, err)

			// A new backend over the same store has no metadata cache.
			cold := newOwnerTestBackend(t, ctx, store)
			meta, err := cold.GetKeyMetadata(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, 1, meta.Version, "the recreated key does not resume the deleted versions")

			sum := sha256.Sum256([]byte("pss after recreate"))
			sig, version, err := cold.SignPSS(ctx, id, sum[:], crypto.SHA256, 0)
			require.NoError(t, err)
			assert.Equal(t, 1, version)

			der, err := cold.ExportPublicKey(ctx, id)
			require.NoError(t, err)
			parsed, err := x509.ParsePKIXPublicKey(der)
			require.NoError(t, err)
			pub, ok := parsed.(*rsa.PublicKey)
			require.True(t, ok)
			require.NoError(t, rsa.VerifyPSS(pub, crypto.SHA256, sum[:], sig,
				&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256}))

			_, err = cold.ExportPublicKeyVersion(ctx, id, 2)
			require.ErrorIs(t, err, ErrKeyNotFound)
		})
	}
}

// TestXKMSBackend_LiteralKeyVersionNeedsParentRecord: an independent literal
// key named like a version ("release_v2") is not taken as the literal key
// "release"'s rotated version on a cold lookup, while a literal key rotated
// through this backend still recovers its version.
func TestXKMSBackend_LiteralKeyVersionNeedsParentRecord(t *testing.T) {
	ctx := context.Background()
	store := newKeyNameGuardXKMS(t)
	kb := newOwnerTestBackend(t, ctx, store)

	_, decoded := decodeXKMSKeyName(kb.xkmsKeyAttributes("release", AlgRSA2048).CN)
	require.False(t, decoded, "the test needs a literal key name")

	_, err := kb.CreateKey(ctx, kb.algorithmToKeyAttributes("release", AlgRSA2048))
	require.NoError(t, err)
	_, err = kb.CreateKey(ctx, kb.algorithmToKeyAttributes(kb.buildVersionedKeyID("release", 2), AlgRSA2048))
	require.NoError(t, err)

	kb.mu.Lock()
	delete(kb.metadata, "release")
	kb.mu.Unlock()

	meta, err := kb.GetKeyMetadata(ctx, "release")
	require.NoError(t, err)
	assert.Equal(t, 1, meta.Version, "an independent literal key is not a version")

	sum := sha256.Sum256([]byte("literal key"))
	sig, version, err := kb.SignPSS(ctx, "release", sum[:], crypto.SHA256, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, version)
	der, err := kb.ExportPublicKey(ctx, "release")
	require.NoError(t, err)
	parsed, err := x509.ParsePKIXPublicKey(der)
	require.NoError(t, err)
	pub, ok := parsed.(*rsa.PublicKey)
	require.True(t, ok)
	require.NoError(t, rsa.VerifyPSS(pub, crypto.SHA256, sum[:], sig,
		&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256}))

	_, err = kb.ExportPublicKeyVersion(ctx, "release", 2)
	require.ErrorIs(t, err, ErrKeyNotFound)

	// A literal key rotated through this backend keeps its version.
	_, err = kb.CreateKey(ctx, kb.algorithmToKeyAttributes("sysrot", AlgRSA2048))
	require.NoError(t, err)
	_, err = kb.RotateKey(ctx, "sysrot")
	require.NoError(t, err)
	kb.mu.Lock()
	delete(kb.metadata, "sysrot")
	kb.mu.Unlock()

	meta, err = kb.GetKeyMetadata(ctx, "sysrot")
	require.NoError(t, err)
	assert.Equal(t, 2, meta.Version, "the cold read recovers the rotated version")
	sig, version, err = kb.SignPSS(ctx, "sysrot", sum[:], crypto.SHA256, 0)
	require.NoError(t, err)
	assert.Equal(t, 2, version)
	der, err = kb.ExportPublicKeyVersion(ctx, "sysrot", 2)
	require.NoError(t, err)
	parsed, err = x509.ParsePKIXPublicKey(der)
	require.NoError(t, err)
	pub, ok = parsed.(*rsa.PublicKey)
	require.True(t, ok)
	require.NoError(t, rsa.VerifyPSS(pub, crypto.SHA256, sum[:], sig,
		&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256}))
}

// RotateKey runs concurrently with PSS signing and version export; run with
// -race, the metadata reads and the rotation's update do not race.
func TestXKMSBackend_RotateKey_ConcurrentWithSignPSS(t *testing.T) {
	ctx := context.Background()
	store := newKeyNameGuardXKMS(t)
	kb := newOwnerTestBackend(t, ctx, store)
	id := "tenant/acme/pss-concurrent"
	_, err := kb.CreateKey(ctx, kb.algorithmToKeyAttributes(id, AlgRSA2048))
	require.NoError(t, err)

	const rotations = 3
	sum := sha256.Sum256([]byte("pss concurrent"))
	var wg sync.WaitGroup
	rotateErrs := make(chan error, rotations)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < rotations; i++ {
			_, err := kb.RotateKey(ctx, id)
			rotateErrs <- err
		}
	}()
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				_, version, err := kb.SignPSS(ctx, id, sum[:], crypto.SHA256, 0)
				if err != nil {
					t.Errorf("SignPSS: %v", err)
					return
				}
				if _, err := kb.ExportPublicKeyVersion(ctx, id, version); err != nil {
					t.Errorf("ExportPublicKeyVersion(%d): %v", version, err)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(rotateErrs)
	for err := range rotateErrs {
		require.NoError(t, err)
	}

	meta, err := kb.GetKeyMetadata(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, 1+rotations, meta.Version)
}

// Both SignPSS methods refuse a hash other than SHA-256/384/512 with
// ErrPSSHash instead of panicking in hash.Size.
func TestSignPSS_RefusesUnsupportedHash(t *testing.T) {
	ctx := context.Background()
	store := newKeyNameGuardXKMS(t)
	kb := newOwnerTestBackend(t, ctx, store)
	id := "tenant/acme/pss-hash"
	_, err := kb.CreateKey(ctx, kb.algorithmToKeyAttributes(id, AlgRSA2048))
	require.NoError(t, err)
	svc := &KMSService{}
	digest := make([]byte, 32)

	for _, h := range []crypto.Hash{crypto.Hash(0), crypto.MD5, crypto.Hash(99)} {
		require.NotPanics(t, func() {
			_, _, err := kb.SignPSS(ctx, id, digest, h, 0)
			require.Error(t, err)
			assert.True(t, errors.Is(err, ErrPSSHash), "backend, hash %d: got %v", uint(h), err)
		})
		require.NotPanics(t, func() {
			_, _, err := svc.SignPSS(ctx, id, digest, h, 0)
			require.Error(t, err)
			assert.True(t, errors.Is(err, ErrPSSHash), "service, hash %d: got %v", uint(h), err)
		})
	}
}

// SignPSS proves ownership with the signer it signs with: an owned tenant
// key signs, and a key whose material was replaced natively after the claim
// is not found.
func TestXKMSBackend_SignPSS_SignsWithOwnedSigner(t *testing.T) {
	ctx := context.Background()
	sum := sha256.Sum256([]byte("owned pss signer"))
	digest := sum[:]

	t.Run("owned tenant key signs", func(t *testing.T) {
		kb := newOwnerTestBackend(t, ctx, newKeyNameGuardXKMS(t))
		id := "tenant/acme/pss-owned"
		_, err := kb.CreateKey(ctx, kb.algorithmToKeyAttributes(id, AlgRSA2048))
		require.NoError(t, err)

		sig, _, err := kb.SignPSS(ctx, id, digest, crypto.SHA256, 0)
		require.NoError(t, err)
		der, err := kb.ExportPublicKey(ctx, id)
		require.NoError(t, err)
		parsed, err := x509.ParsePKIXPublicKey(der)
		require.NoError(t, err)
		pub, ok := parsed.(*rsa.PublicKey)
		require.True(t, ok)
		opts := &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256}
		require.NoError(t, rsa.VerifyPSS(pub, crypto.SHA256, digest, sig, opts))
	})

	t.Run("natively replaced material is not found", func(t *testing.T) {
		kb := newOwnerTestBackend(t, ctx, newKeyNameGuardXKMS(t))
		id := "tenant/acme/pss-replaced"
		_, err := kb.CreateKey(ctx, kb.algorithmToKeyAttributes(id, AlgRSA2048))
		require.NoError(t, err)
		_, err = kb.ExportPublicKey(ctx, id)
		require.NoError(t, err)

		attrs := kb.xkmsKeyAttributes(id, AlgRSA2048)
		attrs.StoreType = xkmssdk.StoreType(string(config.BackendTypeSoftware))
		require.NoError(t, dbxkms.DeleteKey(ctx, attrs))
		_, err = dbxkms.GenerateKeyWithBackend(ctx, "software", attrs)
		require.NoError(t, err)

		signer, err := kb.ownedXKMSSigner(ctx, id, AlgRSA2048)
		require.ErrorIs(t, err, ErrKeyNotFound)
		assert.Nil(t, signer)

		sig, _, err := kb.SignPSS(ctx, id, digest, crypto.SHA256, 0)
		require.ErrorIs(t, err, ErrKeyNotFound)
		assert.Nil(t, sig)
	})
}

// TestXKMSBackend_SignPSS_SaltLengths proves the software backend signs with
// the requested hash and the exact salt length.
func TestXKMSBackend_SignPSS_SaltLengths(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()

	backend, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType: config.BackendTypeSoftware,
		Logger:      &mockLogger{},
	})
	require.NoError(t, err)

	ctx := context.Background()
	rsaID := "pss-salt-rsa-2048"
	_, err = backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
		CN:            rsaID,
		KeyType:       xkmssdk.KeyTypeSigning,
		KeyAlgorithm:  x509.RSA,
		RSAAttributes: &xkmssdk.RSAAttributes{KeySize: 2048},
	})
	require.NoError(t, err)

	der, err := backend.ExportPublicKey(ctx, rsaID)
	require.NoError(t, err)
	parsed, err := x509.ParsePKIXPublicKey(der)
	require.NoError(t, err)
	pub, ok := parsed.(*rsa.PublicKey)
	require.True(t, ok, "expected an RSA public key, got %T", parsed)

	message := []byte("rsa-pss salt message")
	s256 := sha256.Sum256(message)
	s384 := sha512.Sum384(message)
	s512 := sha512.Sum512(message)

	cases := []struct {
		name   string
		hash   crypto.Hash
		digest []byte
		salt   int
	}{
		{"SHA256 salt 20", crypto.SHA256, s256[:], 20},
		{"SHA384 salt 0", crypto.SHA384, s384[:], 0},
		{"SHA384 salt 20", crypto.SHA384, s384[:], 20},
		{"SHA512 salt 64", crypto.SHA512, s512[:], 64},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sig, _, err := backend.SignPSS(ctx, rsaID, tc.digest, tc.hash, tc.salt)
			require.NoError(t, err)

			verifySalt := tc.salt
			if verifySalt == 0 {
				verifySalt = rsa.PSSSaltLengthEqualsHash
			}
			require.NoError(t, rsa.VerifyPSS(pub, tc.hash, tc.digest, sig,
				&rsa.PSSOptions{SaltLength: verifySalt, Hash: tc.hash}))

			if tc.salt == 20 {
				assert.Error(t, rsa.VerifyPSS(pub, tc.hash, tc.digest, sig,
					&rsa.PSSOptions{SaltLength: 32, Hash: tc.hash}), "a wrong salt must not verify")
			}
		})
	}
}

// A digest whose length is not the hash size, or a salt too long for the
// modulus, is refused as a caller error before signing.
func TestXKMSBackend_SignPSS_RefusesBadDigestAndSaltLength(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()

	backend, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType: config.BackendTypeSoftware,
		Logger:      &mockLogger{},
	})
	require.NoError(t, err)

	ctx := context.Background()
	rsaID := "pss-length-rsa-2048"
	_, err = backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
		CN:            rsaID,
		KeyType:       xkmssdk.KeyTypeSigning,
		KeyAlgorithm:  x509.RSA,
		RSAAttributes: &xkmssdk.RSAAttributes{KeySize: 2048},
	})
	require.NoError(t, err)

	sig, _, err := backend.SignPSS(ctx, rsaID, make([]byte, 31), crypto.SHA256, 0)
	require.ErrorIs(t, err, ErrPSSDigestLength)
	assert.Nil(t, sig)

	sum := sha256.Sum256([]byte("pss salt too long"))
	sig, _, err = backend.SignPSS(ctx, rsaID, sum[:], crypto.SHA256, 1000)
	require.ErrorIs(t, err, ErrPSSSaltLength)
	assert.Nil(t, sig)

	// The longest salt the modulus allows still signs, except in FIPS mode,
	// where FIPS 186-5 caps the salt at the hash length.
	sig, _, err = backend.SignPSS(ctx, rsaID, sum[:], crypto.SHA256, 256-32-2)
	if fips140.Enabled() {
		require.ErrorIs(t, err, ErrPSSSaltLength)
		assert.Nil(t, sig)
		return
	}
	require.NoError(t, err)
	assert.NotEmpty(t, sig)
}

// TestXKMSBackend_SignPSS_FIPSCapsSaltAtHashLength: in FIPS mode a salt longer
// than the hash is the caller's error (ErrPSSSaltLength), never an internal
// signing failure, and a salt of exactly the hash length still signs.
func TestXKMSBackend_SignPSS_FIPSCapsSaltAtHashLength(t *testing.T) {
	original := pssFIPSEnabled
	pssFIPSEnabled = func() bool { return true }
	t.Cleanup(func() { pssFIPSEnabled = original })

	cleanup := initXKMSForTest(t)
	defer cleanup()

	backend, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType: config.BackendTypeSoftware,
		Logger:      &mockLogger{},
	})
	require.NoError(t, err)

	ctx := context.Background()
	rsaID := "pss-fips-salt-rsa-2048"
	_, err = backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
		CN:            rsaID,
		KeyType:       xkmssdk.KeyTypeSigning,
		KeyAlgorithm:  x509.RSA,
		RSAAttributes: &xkmssdk.RSAAttributes{KeySize: 2048},
	})
	require.NoError(t, err)

	sum := sha256.Sum256([]byte("pss salt in fips mode"))
	sig, _, err := backend.SignPSS(ctx, rsaID, sum[:], crypto.SHA256, sha256.Size+1)
	require.ErrorIs(t, err, ErrPSSSaltLength)
	assert.Nil(t, sig)

	sig, _, err = backend.SignPSS(ctx, rsaID, sum[:], crypto.SHA256, sha256.Size)
	require.NoError(t, err)
	assert.NotEmpty(t, sig)
}

// TestXKMSBackend_SignPSSAuto_Software signs with the automatic salt length
// (-1) on the software backend. Under GODEBUG=fips140=only the signer caps the
// salt at the hash length, so the signature also verifies with
// PSSSaltLengthEqualsHash; any other negative salt length is refused.
func TestXKMSBackend_SignPSSAuto_Software(t *testing.T) {
	cleanup := initXKMSForTest(t)
	defer cleanup()

	backend, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType: config.BackendTypeSoftware,
		Logger:      &mockLogger{},
	})
	require.NoError(t, err)

	ctx := context.Background()
	rsaID := "pss-auto-rsa-2048"
	_, err = backend.CreateKey(ctx, &xkmssdk.KeyAttributes{
		CN:            rsaID,
		KeyType:       xkmssdk.KeyTypeSigning,
		KeyAlgorithm:  x509.RSA,
		RSAAttributes: &xkmssdk.RSAAttributes{KeySize: 2048},
	})
	require.NoError(t, err)

	der, err := backend.ExportPublicKey(ctx, rsaID)
	require.NoError(t, err)
	parsed, err := x509.ParsePKIXPublicKey(der)
	require.NoError(t, err)
	pub, ok := parsed.(*rsa.PublicKey)
	require.True(t, ok, "expected an RSA public key, got %T", parsed)

	message := []byte("rsa-pss auto salt message")
	s256 := sha256.Sum256(message)
	s384 := sha512.Sum384(message)
	s512 := sha512.Sum512(message)

	cases := []struct {
		name   string
		hash   crypto.Hash
		digest []byte
	}{
		{"SHA256", crypto.SHA256, s256[:]},
		{"SHA384", crypto.SHA384, s384[:]},
		{"SHA512", crypto.SHA512, s512[:]},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sig, _, err := backend.SignPSS(ctx, rsaID, tc.digest, tc.hash, pssSaltLengthAuto)
			require.NoError(t, err)
			require.NoError(t, rsa.VerifyPSS(pub, tc.hash, tc.digest, sig,
				&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthAuto, Hash: tc.hash}))
			if fips140.Enabled() {
				require.NoError(t, rsa.VerifyPSS(pub, tc.hash, tc.digest, sig,
					&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: tc.hash}),
					"in FIPS mode the automatic salt is capped at the hash length")
			} else {
				// Outside FIPS mode the automatic salt is the maximum the
				// key allows; verify that exact length, not just any salt.
				maxSalt := pub.Size() - tc.hash.Size() - 2
				require.NoError(t, rsa.VerifyPSS(pub, tc.hash, tc.digest, sig,
					&rsa.PSSOptions{SaltLength: maxSalt, Hash: tc.hash}),
					"the automatic salt is the maximum length %d", maxSalt)
			}
		})
	}

	t.Run("other negative salt refused", func(t *testing.T) {
		sig, _, err := backend.SignPSS(ctx, rsaID, s256[:], crypto.SHA256, -2)
		require.ErrorIs(t, err, ErrPSSSaltLength)
		assert.Nil(t, sig)
	})
}
