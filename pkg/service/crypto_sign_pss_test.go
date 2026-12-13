package service

import (
	"context"
	"crypto"
	"crypto/elliptic"
	"crypto/fips140"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/json"
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	qbcrypto "github.com/jeremyhahn/go-quicbaas/pkg/crypto"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

func TestValidateSignRequest_Padding(t *testing.T) {
	svc := &cryptoService{}
	base := func(mod func(r *SignRequest)) *SignRequest {
		r := &SignRequest{KeyID: "k", Message: []byte("m")}
		mod(r)
		return r
	}

	tests := []struct {
		name    string
		req     *SignRequest
		wantErr bool
	}{
		{"empty padding", base(func(r *SignRequest) {}), false},
		{"explicit PKCS1V15", base(func(r *SignRequest) { r.Padding = SignaturePaddingPKCS1v15 }), false},
		{"explicit PKCS1V15 SHA384", base(func(r *SignRequest) {
			r.Padding = SignaturePaddingPKCS1v15
			r.HashAlgorithm = HashAlgSHA384
		}), false},
		{"explicit PKCS1V15 SHA3-256", base(func(r *SignRequest) {
			r.Padding = SignaturePaddingPKCS1v15
			r.HashAlgorithm = HashAlgSHA3_256
		}), true},
		{"explicit PKCS1V15 BLAKE2B-256", base(func(r *SignRequest) {
			r.Padding = SignaturePaddingPKCS1v15
			r.HashAlgorithm = HashAlgBLAKE2b256
		}), true},
		{"empty padding SHA3-256", base(func(r *SignRequest) { r.HashAlgorithm = HashAlgSHA3_256 }), false},
		{"PSS SHA256 salt 0", base(func(r *SignRequest) {
			r.Padding = SignaturePaddingPSS
			r.HashAlgorithm = HashAlgSHA256
		}), false},
		{"PSS default hash", base(func(r *SignRequest) { r.Padding = SignaturePaddingPSS }), false},
		{"PSS SHA512 salt 64 MGF1 SHA512", base(func(r *SignRequest) {
			r.Padding = SignaturePaddingPSS
			r.HashAlgorithm = HashAlgSHA512
			r.PSSSaltLength = 64
			r.MGF1Hash = HashAlgSHA512
		}), false},
		{"bad padding name", base(func(r *SignRequest) { r.Padding = "OAEP" }), true},
		{"PSS with SHA1", base(func(r *SignRequest) {
			r.Padding = SignaturePaddingPSS
			r.HashAlgorithm = "SHA1"
		}), true},
		{"PSS with SHA3-256", base(func(r *SignRequest) {
			r.Padding = SignaturePaddingPSS
			r.HashAlgorithm = HashAlgSHA3_256
		}), true},
		{"PSS negative salt", base(func(r *SignRequest) {
			r.Padding = SignaturePaddingPSS
			r.PSSSaltLength = -2
		}), true},
		{"PSS auto salt", base(func(r *SignRequest) {
			r.Padding = SignaturePaddingPSS
			r.PSSSaltLength = PSSSaltLengthAuto
		}), false},
		{"PKCS1v15 with auto salt", base(func(r *SignRequest) {
			r.Padding = SignaturePaddingPKCS1v15
			r.PSSSaltLength = PSSSaltLengthAuto
		}), true},
		{"PSS MGF1 differs from hash", base(func(r *SignRequest) {
			r.Padding = SignaturePaddingPSS
			r.HashAlgorithm = HashAlgSHA256
			r.MGF1Hash = HashAlgSHA384
		}), true},
		{"salt without PSS", base(func(r *SignRequest) { r.PSSSaltLength = 32 }), true},
		{"MGF1 without PSS", base(func(r *SignRequest) { r.MGF1Hash = HashAlgSHA256 }), true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := svc.validateSignRequest(tc.req)
			if tc.wantErr {
				require.Error(t, err)
				require.True(t, IsInvalidInput(err), "got %v", err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestValidateSignRequest_HashAlgorithm checks that a sign request names a
// supported hash or none (the SHA256 default), for every padding mode.
func TestValidateSignRequest_HashAlgorithm(t *testing.T) {
	svc := &cryptoService{}
	for _, padding := range []SignaturePadding{"", SignaturePaddingPKCS1v15, SignaturePaddingPSS} {
		t.Run("MD5 "+string(padding), func(t *testing.T) {
			err := svc.validateSignRequest(&SignRequest{KeyID: "k", Message: []byte("m"), HashAlgorithm: "MD5", Padding: padding})
			require.Error(t, err)
			var qbErr *errors.QBError
			require.True(t, stderrors.As(err, &qbErr), "got %T: %v", err, err)
			assert.Equal(t, errors.ErrInvalidInput, qbErr.Code)
		})
		t.Run("MD5 pre_hashed "+string(padding), func(t *testing.T) {
			err := svc.validateSignRequest(&SignRequest{KeyID: "k", Message: []byte("m"), HashAlgorithm: "MD5", PreHashed: true, Padding: padding})
			require.Error(t, err)
		})
		t.Run("empty hash "+string(padding), func(t *testing.T) {
			require.NoError(t, svc.validateSignRequest(&SignRequest{KeyID: "k", Message: []byte("m"), Padding: padding}))
		})
	}
	for _, h := range []HashAlgorithm{HashAlgSHA256, HashAlgSHA384, HashAlgSHA512, HashAlgSHA3_256, HashAlgSHA3_384, HashAlgSHA3_512, HashAlgBLAKE2b256, HashAlgBLAKE2b512} {
		require.NoError(t, svc.validateSignRequest(&SignRequest{KeyID: "k", Message: []byte("m"), HashAlgorithm: h}), string(h))
	}
}

func TestCryptoSign_PSS_RealSoftwareBackend(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	kmsSvc := newKMSService(manager, newMockLogger())

	const keyName = "pss-signing-key"
	_, err := kmsSvc.GenerateKey(ctx, &GenerateKeyRequest{
		Name: keyName,
		KeyAttributes: &xkmssdk.KeyAttributes{
			CN:            keyName,
			KeyType:       xkmssdk.KeyTypeSigning,
			KeyAlgorithm:  x509.RSA,
			RSAAttributes: &xkmssdk.RSAAttributes{KeySize: 2048},
		},
		Usage: []KeyUsage{KeyUsageSign},
	})
	require.NoError(t, err)

	pubResp, err := kmsSvc.GetPublicKey(ctx, &GetPublicKeyRequest{KeyID: keyName})
	require.NoError(t, err)
	parsed, err := x509.ParsePKIXPublicKey(pubResp.PublicKey)
	require.NoError(t, err)
	pub, ok := parsed.(*rsa.PublicKey)
	require.True(t, ok, "expected an RSA public key, got %T", parsed)

	cryptoSvc := newCryptoService(qbcrypto.NewMemoryCryptoManager(manager), manager, newMockLogger(), nil)

	message := []byte("sign me with RSA-PSS")
	sum := sha256.Sum256(message)
	opts := &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256}

	t.Run("message hashed by the service", func(t *testing.T) {
		resp, err := cryptoSvc.Sign(ctx, &SignRequest{
			KeyID:         keyName,
			Message:       message,
			HashAlgorithm: HashAlgSHA256,
			Padding:       SignaturePaddingPSS,
		})
		require.NoError(t, err)
		require.NoError(t, rsa.VerifyPSS(pub, crypto.SHA256, sum[:], resp.Signature, opts))
	})

	t.Run("pre-hashed digest", func(t *testing.T) {
		resp, err := cryptoSvc.Sign(ctx, &SignRequest{
			KeyID:         keyName,
			Message:       sum[:],
			HashAlgorithm: HashAlgSHA256,
			PreHashed:     true,
			Padding:       SignaturePaddingPSS,
		})
		require.NoError(t, err)
		require.NoError(t, rsa.VerifyPSS(pub, crypto.SHA256, sum[:], resp.Signature, opts))
	})
}

// TestCryptoSign_ExplicitPKCS1v15_RefusesNonRSAKey proves an explicit
// PKCS1V15 padding is refused for an ECDSA key, while an omitted padding
// still signs with it.
func TestCryptoSign_ExplicitPKCS1v15_RefusesNonRSAKey(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	kmsSvc := newKMSService(manager, newMockLogger())

	const keyName = "pkcs1-ecdsa-key"
	_, err := kmsSvc.GenerateKey(ctx, &GenerateKeyRequest{
		Name: keyName,
		KeyAttributes: &xkmssdk.KeyAttributes{
			CN:            keyName,
			KeyType:       xkmssdk.KeyTypeSigning,
			KeyAlgorithm:  x509.ECDSA,
			ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
		},
		Usage: []KeyUsage{KeyUsageSign},
	})
	require.NoError(t, err)

	cryptoSvc := newCryptoService(qbcrypto.NewMemoryCryptoManager(manager), manager, newMockLogger(), nil)
	message := []byte("sign me")

	t.Run("explicit PKCS1V15 is invalid input", func(t *testing.T) {
		resp, err := cryptoSvc.Sign(ctx, &SignRequest{
			KeyID:         keyName,
			Message:       message,
			HashAlgorithm: HashAlgSHA256,
			Padding:       SignaturePaddingPKCS1v15,
		})
		require.Error(t, err)
		require.Nil(t, resp)
		require.True(t, IsInvalidInput(err), "got %v", err)
	})

	t.Run("omitted padding still signs", func(t *testing.T) {
		resp, err := cryptoSvc.Sign(ctx, &SignRequest{
			KeyID:         keyName,
			Message:       message,
			HashAlgorithm: HashAlgSHA256,
		})
		require.NoError(t, err)
		require.NotEmpty(t, resp.Signature)
	})
}

// generateRSASigningKeyForTest creates a 2048-bit RSA signing key through
// the KMS service and returns the service.
func generateRSASigningKeyForTest(t *testing.T, kmsSvc *kmsServiceImpl, keyName string) {
	t.Helper()
	_, err := kmsSvc.GenerateKey(systemTenantCtx(), &GenerateKeyRequest{
		Name: keyName,
		KeyAttributes: &xkmssdk.KeyAttributes{
			CN:            keyName,
			KeyType:       xkmssdk.KeyTypeSigning,
			KeyAlgorithm:  x509.RSA,
			RSAAttributes: &xkmssdk.RSAAttributes{KeySize: 2048},
		},
		Usage: []KeyUsage{KeyUsageSign},
	})
	require.NoError(t, err)
}

// TestCryptoSign_PSS_RefusesDisabledVersion checks that a key version whose
// stored status is not enabled cannot sign with PSS.
func TestCryptoSign_PSS_RefusesDisabledVersion(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	kmsSvc := newKMSService(manager, newMockLogger())
	const keyName = "pss-disabled-version-key"
	generateRSASigningKeyForTest(t, kmsSvc, keyName)

	cryptoSvc := newCryptoService(qbcrypto.NewMemoryCryptoManager(manager), manager, newMockLogger(), nil)
	cryptoSvc.kmsSvc = kmsSvc
	req := &SignRequest{
		KeyID:         keyName,
		Message:       []byte("sign me with RSA-PSS"),
		HashAlgorithm: HashAlgSHA256,
		Padding:       SignaturePaddingPSS,
	}

	_, err := kmsSvc.UpdateKeyStatus(ctx, &UpdateKeyStatusRequest{KeyID: keyName, Version: 1, Status: KeyStatusDisabled})
	require.NoError(t, err)

	resp, err := cryptoSvc.Sign(ctx, req)
	require.Error(t, err)
	require.Nil(t, resp)
	require.True(t, IsInvalidInput(err), "got %v", err)

	_, err = kmsSvc.UpdateKeyStatus(ctx, &UpdateKeyStatusRequest{KeyID: keyName, Version: 1, Status: KeyStatusEnabled})
	require.NoError(t, err)

	resp, err = cryptoSvc.Sign(ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, resp.Signature)
}

// pssStatusKVStore answers every Get with err.
type pssStatusKVStore struct {
	covMockKVStore
	err error
}

func (s *pssStatusKVStore) Get(_ context.Context, _ string) ([]byte, error) { return nil, s.err }

// A failed version-status read must not let a PSS signature through: the
// status check fails closed, while a confirmed absence still signs.
func TestCryptoSign_PSS_StatusLookupErrorFailsClosed(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	kmsSvc := newKMSService(manager, newMockLogger())
	const keyName = "pss-status-lookup-error-key"
	generateRSASigningKeyForTest(t, kmsSvc, keyName)

	cryptoSvc := newCryptoService(qbcrypto.NewMemoryCryptoManager(manager), manager, newMockLogger(), nil)
	cryptoSvc.kmsSvc = kmsSvc
	req := &SignRequest{
		KeyID:         keyName,
		Message:       []byte("sign me with RSA-PSS"),
		HashAlgorithm: HashAlgSHA256,
		Padding:       SignaturePaddingPSS,
	}

	kmsSvc.kvStore = &pssStatusKVStore{err: stderrors.New("storage unavailable")}
	resp, err := cryptoSvc.Sign(ctx, req)
	require.Error(t, err)
	require.Nil(t, resp)
	var qbErr *errors.QBError
	require.True(t, stderrors.As(err, &qbErr), "got %v", err)
	require.Equal(t, errors.ErrStorage, qbErr.Code, "got %v", err)

	kmsSvc.kvStore = &pssStatusKVStore{err: &errors.QBError{Code: errors.ErrNotFound, Op: "kv.Get"}}
	resp, err = cryptoSvc.Sign(ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, resp.Signature)
}

// A pre-hashed PSS message whose length is not the hash size is invalid
// input, not a signing failure.
func TestCryptoSign_PSS_ShortDigestIsInvalidInput(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	kmsSvc := newKMSService(manager, newMockLogger())
	const keyName = "pss-short-digest-key"
	generateRSASigningKeyForTest(t, kmsSvc, keyName)

	cryptoSvc := newCryptoService(qbcrypto.NewMemoryCryptoManager(manager), manager, newMockLogger(), nil)
	cryptoSvc.kmsSvc = kmsSvc
	resp, err := cryptoSvc.Sign(ctx, &SignRequest{
		KeyID:         keyName,
		Message:       make([]byte, 31),
		HashAlgorithm: HashAlgSHA256,
		PreHashed:     true,
		Padding:       SignaturePaddingPSS,
	})
	require.Error(t, err)
	require.Nil(t, resp)
	require.True(t, IsInvalidInput(err), "got %v", err)
}

// TestCryptoSign_ExplicitPKCS1v15_FailsClosed checks that an explicit
// PKCS1V15 request is refused when the key algorithm cannot be confirmed.
func TestCryptoSign_ExplicitPKCS1v15_FailsClosed(t *testing.T) {
	ctx := systemTenantCtx()
	req := func(keyID string) *SignRequest {
		return &SignRequest{
			KeyID:         keyID,
			Message:       []byte("sign me"),
			HashAlgorithm: HashAlgSHA256,
			Padding:       SignaturePaddingPKCS1v15,
		}
	}

	t.Run("missing key is not found", func(t *testing.T) {
		manager, cleanup := realKMSManagerForTest(t)
		defer cleanup()
		cryptoSvc := newCryptoService(&mockCryptoManager{}, manager, newMockLogger(), nil)
		resp, err := cryptoSvc.Sign(ctx, req("no-such-key"))
		require.Error(t, err)
		require.Nil(t, resp)
		require.True(t, IsNotFound(err), "got %v", err)
	})

	t.Run("empty algorithm is invalid input", func(t *testing.T) {
		manager := &mockKMSManager{getKeyFn: func(context.Context, string) (interface{}, error) {
			return &kms.KeyMetadata{}, nil
		}}
		cryptoSvc := newCryptoService(&mockCryptoManager{}, manager, newMockLogger(), nil)
		resp, err := cryptoSvc.Sign(ctx, req("unknown-alg-key"))
		require.Error(t, err)
		require.Nil(t, resp)
		require.True(t, IsInvalidInput(err), "got %v", err)
	})

	t.Run("nil key manager is invalid input", func(t *testing.T) {
		cryptoSvc := newCryptoService(&mockCryptoManager{}, nil, newMockLogger(), nil)
		resp, err := cryptoSvc.Sign(ctx, req("any-key"))
		require.Error(t, err)
		require.Nil(t, resp)
		require.True(t, IsInvalidInput(err), "got %v", err)
	})

	t.Run("RSA key still signs", func(t *testing.T) {
		manager, cleanup := realKMSManagerForTest(t)
		defer cleanup()
		kmsSvc := newKMSService(manager, newMockLogger())
		const keyName = "pkcs1-rsa-key"
		generateRSASigningKeyForTest(t, kmsSvc, keyName)
		cryptoSvc := newCryptoService(qbcrypto.NewMemoryCryptoManager(manager), manager, newMockLogger(), nil)
		resp, err := cryptoSvc.Sign(ctx, req(keyName))
		require.NoError(t, err)
		require.NotEmpty(t, resp.Signature)
	})
}

// stubPSSKMSManager is a key manager whose SignPSS returns a fixed error.
type stubPSSKMSManager struct {
	*mockKMSManager
	err error
}

func (m *stubPSSKMSManager) SignPSS(context.Context, string, []byte, crypto.Hash, int) ([]byte, int, error) {
	return nil, 0, m.err
}

// TestCryptoSign_PSS_ErrorCodes checks that an unsupported PSS key or
// backend is invalid input, not an encryption error.
func TestCryptoSign_PSS_ErrorCodes(t *testing.T) {
	ctx := systemTenantCtx()
	digest := sha256.Sum256([]byte("pss error codes"))
	sign := func(t *testing.T, err error) error {
		t.Helper()
		manager := &stubPSSKMSManager{mockKMSManager: &mockKMSManager{}, err: err}
		cryptoSvc := newCryptoService(&mockCryptoManager{}, manager, newMockLogger(), nil)
		resp, signErr := cryptoSvc.Sign(ctx, &SignRequest{
			KeyID:         "pss-stub-key",
			Message:       digest[:],
			HashAlgorithm: HashAlgSHA256,
			PreHashed:     true,
			Padding:       SignaturePaddingPSS,
		})
		require.Error(t, signErr)
		require.Nil(t, resp)
		return signErr
	}
	code := func(t *testing.T, err error) errors.ErrorCode {
		t.Helper()
		var qbErr *errors.QBError
		require.True(t, stderrors.As(err, &qbErr), "got %T %v", err, err)
		return qbErr.Code
	}

	t.Run("unsupported PSS is invalid input", func(t *testing.T) {
		err := sign(t, kms.ErrPSSNotSupported)
		assert.Equal(t, errors.ErrInvalidInput, code(t, err), "got %v", err)
	})
	t.Run("invalid salt length is invalid input", func(t *testing.T) {
		err := sign(t, kms.ErrPSSSaltLength)
		assert.Equal(t, errors.ErrInvalidInput, code(t, err), "got %v", err)
	})
	t.Run("wrong digest length is invalid input", func(t *testing.T) {
		err := sign(t, kms.ErrPSSDigestLength)
		assert.Equal(t, errors.ErrInvalidInput, code(t, err), "got %v", err)
	})
	t.Run("invalid input from the key service stays invalid input", func(t *testing.T) {
		err := sign(t, &errors.QBError{Code: errors.ErrInvalidInput, Op: "kms.SignPSS", Err: stderrors.New("unsupported")})
		assert.Equal(t, errors.ErrInvalidInput, code(t, err), "got %v", err)
	})
	t.Run("another error is an encryption error", func(t *testing.T) {
		err := sign(t, stderrors.New("hardware fault"))
		assert.Equal(t, errors.ErrEncryption, code(t, err), "got %v", err)
	})
	t.Run("missing key is not found", func(t *testing.T) {
		err := sign(t, kms.ErrKeyNotFound)
		assert.Equal(t, errors.ErrNotFound, code(t, err), "got %v", err)
	})
}

// TestCryptoSign_PSSAuto_RealSoftwareBackend is the server half of the
// SDK-to-software-backend round trip for the automatic salt: the Go SDK sends
// PSSSaltLengthAuto (-1) for rsa.PSSSaltLengthAuto, and the service signs it
// with the signer's own salt policy (the hash length under fips140=only).
func TestCryptoSign_PSSAuto_RealSoftwareBackend(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	kmsSvc := newKMSService(manager, newMockLogger())

	const keyName = "pss-auto-signing-key"
	_, err := kmsSvc.GenerateKey(ctx, &GenerateKeyRequest{
		Name: keyName,
		KeyAttributes: &xkmssdk.KeyAttributes{
			CN:            keyName,
			KeyType:       xkmssdk.KeyTypeSigning,
			KeyAlgorithm:  x509.RSA,
			RSAAttributes: &xkmssdk.RSAAttributes{KeySize: 2048},
		},
		Usage: []KeyUsage{KeyUsageSign},
	})
	require.NoError(t, err)

	pubResp, err := kmsSvc.GetPublicKey(ctx, &GetPublicKeyRequest{KeyID: keyName})
	require.NoError(t, err)
	parsed, err := x509.ParsePKIXPublicKey(pubResp.PublicKey)
	require.NoError(t, err)
	pub, ok := parsed.(*rsa.PublicKey)
	require.True(t, ok, "expected an RSA public key, got %T", parsed)

	cryptoSvc := newCryptoService(qbcrypto.NewMemoryCryptoManager(manager), manager, newMockLogger(), nil)

	sum := sha256.Sum256([]byte("sign me with an automatic RSA-PSS salt"))
	resp, err := cryptoSvc.Sign(ctx, &SignRequest{
		KeyID:         keyName,
		Message:       sum[:],
		HashAlgorithm: HashAlgSHA256,
		PreHashed:     true,
		Padding:       SignaturePaddingPSS,
		PSSSaltLength: PSSSaltLengthAuto,
	})
	require.NoError(t, err)
	require.NoError(t, rsa.VerifyPSS(pub, crypto.SHA256, sum[:], resp.Signature,
		&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthAuto, Hash: crypto.SHA256}))
	if fips140.Enabled() {
		require.NoError(t, rsa.VerifyPSS(pub, crypto.SHA256, sum[:], resp.Signature,
			&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256}),
			"in FIPS mode the automatic salt is capped at the hash length")
	}
}

// TestCryptoSign_PSS_SHA384_RealSoftwareBackend signs with RSA-PSS and
// SHA-384, a raw message (hashed by the service) and a pre-hashed digest.
func TestCryptoSign_PSS_SHA384_RealSoftwareBackend(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	kmsSvc := newKMSService(manager, newMockLogger())

	const keyName = "pss-sha384-signing-key"
	_, err := kmsSvc.GenerateKey(ctx, &GenerateKeyRequest{
		Name: keyName,
		KeyAttributes: &xkmssdk.KeyAttributes{
			CN:            keyName,
			KeyType:       xkmssdk.KeyTypeSigning,
			KeyAlgorithm:  x509.RSA,
			RSAAttributes: &xkmssdk.RSAAttributes{KeySize: 2048},
		},
		Usage: []KeyUsage{KeyUsageSign},
	})
	require.NoError(t, err)

	pubResp, err := kmsSvc.GetPublicKey(ctx, &GetPublicKeyRequest{KeyID: keyName})
	require.NoError(t, err)
	parsed, err := x509.ParsePKIXPublicKey(pubResp.PublicKey)
	require.NoError(t, err)
	pub, ok := parsed.(*rsa.PublicKey)
	require.True(t, ok, "expected an RSA public key, got %T", parsed)

	cryptoSvc := newCryptoService(qbcrypto.NewMemoryCryptoManager(manager), manager, newMockLogger(), nil)

	message := []byte("sign me with RSA-PSS and SHA-384")
	sum := sha512.Sum384(message)
	opts := &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA384}

	t.Run("message hashed by the service", func(t *testing.T) {
		resp, err := cryptoSvc.Sign(ctx, &SignRequest{
			KeyID:         keyName,
			Message:       message,
			HashAlgorithm: HashAlgSHA384,
			Padding:       SignaturePaddingPSS,
		})
		require.NoError(t, err)
		require.NoError(t, rsa.VerifyPSS(pub, crypto.SHA384, sum[:], resp.Signature, opts))
	})

	t.Run("pre-hashed digest", func(t *testing.T) {
		resp, err := cryptoSvc.Sign(ctx, &SignRequest{
			KeyID:         keyName,
			Message:       sum[:],
			HashAlgorithm: HashAlgSHA384,
			PreHashed:     true,
			Padding:       SignaturePaddingPSS,
		})
		require.NoError(t, err)
		require.NoError(t, rsa.VerifyPSS(pub, crypto.SHA384, sum[:], resp.Signature, opts))
	})
}

func TestCryptoSign_PSS_AfterRotation(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	kmsSvc := newKMSService(manager, newMockLogger())
	const keyName = "pss-rotated-key"
	generateRSASigningKeyForTest(t, kmsSvc, keyName)

	cryptoSvc := newCryptoService(qbcrypto.NewMemoryCryptoManager(manager), manager, newMockLogger(), nil)
	cryptoSvc.kmsSvc = kmsSvc
	signReq := func(msg []byte) *SignRequest {
		return &SignRequest{KeyID: keyName, Message: msg, HashAlgorithm: HashAlgSHA256, Padding: SignaturePaddingPSS}
	}
	opts := &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256}
	publicKey := func(version uint64) *rsa.PublicKey {
		t.Helper()
		resp, err := kmsSvc.GetPublicKey(ctx, &GetPublicKeyRequest{KeyID: keyName, Version: version})
		require.NoError(t, err)
		require.Equal(t, version, resp.Version)
		parsed, err := x509.ParsePKIXPublicKey(resp.PublicKey)
		require.NoError(t, err)
		pub, ok := parsed.(*rsa.PublicKey)
		require.True(t, ok)
		return pub
	}

	m1 := []byte("signed by version 1")
	resp1, err := cryptoSvc.Sign(ctx, signReq(m1))
	require.NoError(t, err)
	require.Equal(t, uint64(1), resp1.KeyVersion)

	rot, err := kmsSvc.RotateKey(ctx, &RotateKeyRequest{KeyID: keyName})
	require.NoError(t, err)
	require.Equal(t, uint64(2), rot.NewVersion)

	// What the rotation grace job does to the old version.
	_, err = kmsSvc.UpdateKeyStatus(ctx, &UpdateKeyStatusRequest{KeyID: keyName, Version: 1, Status: KeyStatusDisabled})
	require.NoError(t, err)

	m2 := []byte("signed by version 2")
	resp2, err := cryptoSvc.Sign(ctx, signReq(m2))
	require.NoError(t, err, "PSS must keep signing after the old version is disabled")
	require.Equal(t, uint64(2), resp2.KeyVersion)

	d2 := sha256.Sum256(m2)
	require.NoError(t, rsa.VerifyPSS(publicKey(2), crypto.SHA256, d2[:], resp2.Signature, opts))
	d1 := sha256.Sum256(m1)
	require.NoError(t, rsa.VerifyPSS(publicKey(1), crypto.SHA256, d1[:], resp1.Signature, opts))

	_, err = kmsSvc.GetPublicKey(ctx, &GetPublicKeyRequest{KeyID: keyName, Version: 3})
	require.Error(t, err)
	require.True(t, IsNotFound(err), "got %v", err)

	_, err = kmsSvc.UpdateKeyStatus(ctx, &UpdateKeyStatusRequest{KeyID: keyName, Version: 2, Status: KeyStatusDisabled})
	require.NoError(t, err)
	resp, err := cryptoSvc.Sign(ctx, signReq(m2))
	require.Error(t, err)
	require.Nil(t, resp)
	require.True(t, IsInvalidInput(err), "got %v", err)
}

// TestKMSGetPublicKey_UnversionedAfterRotationIsVersion1: an unversioned
// request returns the base key, so after a rotation it is labelled version 1,
// not the current version.
func TestKMSGetPublicKey_UnversionedAfterRotationIsVersion1(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	kmsSvc := newKMSService(manager, newMockLogger())
	const keyName = "unversioned-public-key-after-rotation"
	generateRSASigningKeyForTest(t, kmsSvc, keyName)

	_, err := kmsSvc.RotateKey(ctx, &RotateKeyRequest{KeyID: keyName})
	require.NoError(t, err)

	unversioned, err := kmsSvc.GetPublicKey(ctx, &GetPublicKeyRequest{KeyID: keyName})
	require.NoError(t, err)
	v1, err := kmsSvc.GetPublicKey(ctx, &GetPublicKeyRequest{KeyID: keyName, Version: 1})
	require.NoError(t, err)
	v2, err := kmsSvc.GetPublicKey(ctx, &GetPublicKeyRequest{KeyID: keyName, Version: 2})
	require.NoError(t, err)

	require.Equal(t, uint64(1), unversioned.Version)
	require.Equal(t, v1.PublicKey, unversioned.PublicKey)
	require.NotEqual(t, v2.PublicKey, unversioned.PublicKey)
}

// An explicit PKCS#1 v1.5 request signs with version 1, so a disabled
// version 1 refuses it and nothing is signed.
func TestCryptoSign_ExplicitPKCS1v15_RefusesDisabledVersion(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	kmsSvc := newKMSService(manager, newMockLogger())
	const keyName = "pkcs1v15-disabled-version-key"
	generateRSASigningKeyForTest(t, kmsSvc, keyName)

	cryptoSvc := newCryptoService(qbcrypto.NewMemoryCryptoManager(manager), manager, newMockLogger(), nil)
	cryptoSvc.kmsSvc = kmsSvc
	req := &SignRequest{
		KeyID:         keyName,
		Message:       []byte("sign me with PKCS#1 v1.5"),
		HashAlgorithm: HashAlgSHA256,
		Padding:       SignaturePaddingPKCS1v15,
	}

	_, err := kmsSvc.UpdateKeyStatus(ctx, &UpdateKeyStatusRequest{KeyID: keyName, Version: 1, Status: KeyStatusDisabled})
	require.NoError(t, err)

	resp, err := cryptoSvc.Sign(ctx, req)
	require.Error(t, err)
	require.Nil(t, resp)
	require.True(t, IsInvalidInput(err), "got %v", err)

	_, err = kmsSvc.UpdateKeyStatus(ctx, &UpdateKeyStatusRequest{KeyID: keyName, Version: 1, Status: KeyStatusEnabled})
	require.NoError(t, err)

	resp, err = cryptoSvc.Sign(ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, resp.Signature)
}

// TestCryptoSign_OmittedPadding_RefusesDisabledVersion: a request with no
// padding signs with the base key (version 1) and must honour its status.
func TestCryptoSign_OmittedPadding_RefusesDisabledVersion(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	kmsSvc := newKMSService(manager, newMockLogger())
	const keyName = "omitted-padding-disabled-version-key"
	generateRSASigningKeyForTest(t, kmsSvc, keyName)

	cryptoSvc := newCryptoService(qbcrypto.NewMemoryCryptoManager(manager), manager, newMockLogger(), nil)
	cryptoSvc.kmsSvc = kmsSvc
	req := &SignRequest{
		KeyID:         keyName,
		Message:       []byte("sign me with the default padding"),
		HashAlgorithm: HashAlgSHA256,
	}

	_, err := kmsSvc.UpdateKeyStatus(ctx, &UpdateKeyStatusRequest{KeyID: keyName, Version: 1, Status: KeyStatusDisabled})
	require.NoError(t, err)

	resp, err := cryptoSvc.Sign(ctx, req)
	require.Error(t, err)
	require.Nil(t, resp)
	require.True(t, IsInvalidInput(err), "got %v", err)

	_, err = kmsSvc.UpdateKeyStatus(ctx, &UpdateKeyStatusRequest{KeyID: keyName, Version: 1, Status: KeyStatusEnabled})
	require.NoError(t, err)

	resp, err = cryptoSvc.Sign(ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, resp.Signature)
}

// failingPutStatusKVStore holds a stored enabled status record and fails
// every write.
type failingPutStatusKVStore struct {
	covMockKVStore
	stored []byte
}

func (s *failingPutStatusKVStore) Get(_ context.Context, _ string) ([]byte, error) {
	return s.stored, nil
}

func (s *failingPutStatusKVStore) Put(_ context.Context, _ string, _ []byte) error {
	return stderrors.New("storage unavailable")
}

// TestKMSUpdateKeyStatus_FailedStatusWriteIsNotAcknowledged: a version status
// that cannot be stored is reported as a storage error, and neither the
// stored record nor the local cache changes.
func TestKMSUpdateKeyStatus_FailedStatusWriteIsNotAcknowledged(t *testing.T) {
	manager, cleanup := realKMSManagerForTest(t)
	defer cleanup()

	ctx := systemTenantCtx()
	kmsSvc := newKMSService(manager, newMockLogger())
	const keyName = "failed-status-write-key"
	generateRSASigningKeyForTest(t, kmsSvc, keyName)

	stored, err := json.Marshal(&persistedVersionStatus{Status: string(KeyStatusEnabled)})
	require.NoError(t, err)
	kmsSvc.kvStore = &failingPutStatusKVStore{stored: stored}

	resp, err := kmsSvc.UpdateKeyStatus(ctx, &UpdateKeyStatusRequest{KeyID: keyName, Version: 1, Status: KeyStatusDisabled})
	require.Error(t, err)
	require.Nil(t, resp)
	var qbErr *errors.QBError
	require.True(t, stderrors.As(err, &qbErr), "got %v", err)
	require.Equal(t, errors.ErrStorage, qbErr.Code, "got %v", err)

	status, err := kmsSvc.getVersionStatusChecked(ctx, keyName, 1)
	require.NoError(t, err)
	require.Equal(t, KeyStatusEnabled, status)
	kmsSvc.versionStatus.Range(func(key, value any) bool {
		info, ok := value.(*versionStatusInfo)
		require.True(t, ok)
		require.NotEqual(t, KeyStatusDisabled, info.Status, "cache entry %v", key)
		return true
	})
}
