package kms

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	_ "crypto/sha256" // links SHA-256 for crypto.Hash.New
	_ "crypto/sha512" // links SHA-384 and SHA-512 for crypto.Hash.New
	"crypto/x509"
	"errors"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// Key IDs of the keys newSoftwareSigners creates.
const (
	signerTestRSA     = "signer-rsa-2048"
	signerTestP256    = "signer-ecdsa-p256"
	signerTestP384    = "signer-ecdsa-p384"
	signerTestP521    = "signer-ecdsa-p521"
	signerTestEd25519 = "signer-ed25519"
)

// newSoftwareSigners creates one key of each signing type on the software
// backend and returns the crypto.Signer of each, by key ID.
func newSoftwareSigners(t *testing.T) map[string]crypto.Signer {
	t.Helper()
	t.Cleanup(initXKMSForTest(t))

	backend, err := NewXKMSBackend(&XKMSBackendConfig{
		BackendType: config.BackendTypeSoftware,
		Logger:      &mockLogger{},
	})
	require.NoError(t, err)
	svc, err := NewKMSService(&KMSServiceOptions{Registry: registryWithBackend(backend)})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, svc.Close()) })

	ctx := context.Background()
	signers := make(map[string]crypto.Signer)
	for _, attrs := range []*xkmssdk.KeyAttributes{
		{CN: signerTestRSA, KeyAlgorithm: x509.RSA, RSAAttributes: &xkmssdk.RSAAttributes{KeySize: 2048}},
		{CN: signerTestP256, KeyAlgorithm: x509.ECDSA, ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()}},
		{CN: signerTestP384, KeyAlgorithm: x509.ECDSA, ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P384()}},
		{CN: signerTestP521, KeyAlgorithm: x509.ECDSA, ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P521()}},
		{CN: signerTestEd25519, KeyAlgorithm: x509.Ed25519},
	} {
		attrs.KeyType = xkmssdk.KeyTypeSigning
		keyID := attrs.CN
		_, err := backend.CreateKey(ctx, attrs)
		require.NoError(t, err, keyID)
		signer, err := svc.Signer(ctx, keyID)
		require.NoError(t, err, keyID)
		signers[keyID] = signer
	}
	return signers
}

// signerTestInput returns what a crypto.Signer caller passes for the message:
// its digest, or the message itself for a zero hash.
func signerTestInput(hash crypto.Hash, message []byte) []byte {
	if hash == crypto.Hash(0) {
		return message
	}
	h := hash.New()
	h.Write(message)
	return h.Sum(nil)
}

// TestKMSSigner_SignatureVerifies proves the signer takes its input as the
// digest and does not hash it again: the standard library verifies the
// signature of every supported key type over that same digest.
func TestKMSSigner_SignatureVerifies(t *testing.T) {
	signers := newSoftwareSigners(t)
	message := []byte("a message a KMS key signs")

	tests := []struct {
		keyID string
		opts  crypto.SignerOpts
	}{
		{signerTestRSA, crypto.SHA256},
		{signerTestP256, crypto.SHA256},
		{signerTestP384, crypto.SHA384},
		{signerTestP521, crypto.SHA512},
		{signerTestEd25519, crypto.Hash(0)},
		{signerTestEd25519, &ed25519.Options{}},
	}
	for _, tt := range tests {
		t.Run(tt.keyID, func(t *testing.T) {
			signer := signers[tt.keyID]
			input := signerTestInput(tt.opts.HashFunc(), message)

			sig, err := signer.Sign(rand.Reader, input, tt.opts)
			require.NoError(t, err)

			switch pub := signer.Public().(type) {
			case *rsa.PublicKey:
				require.NoError(t, rsa.VerifyPKCS1v15(pub, tt.opts.HashFunc(), input, sig))
			case *ecdsa.PublicKey:
				require.True(t, ecdsa.VerifyASN1(pub, input, sig))
			case ed25519.PublicKey:
				require.True(t, ed25519.Verify(pub, message, sig))
			default:
				t.Fatalf("unexpected public key type %T", pub)
			}
		})
	}
}

// TestKMSSigner_RefusesUnsupportedOptions proves the signer refuses, as
// invalid input, options that name a signature other than the one it makes.
func TestKMSSigner_RefusesUnsupportedOptions(t *testing.T) {
	signers := newSoftwareSigners(t)
	message := []byte("a message a KMS key signs")
	sha256Digest := signerTestInput(crypto.SHA256, message)
	sha384Digest := signerTestInput(crypto.SHA384, message)
	sha512Digest := signerTestInput(crypto.SHA512, message)

	tests := []struct {
		name      string
		keyID     string
		digest    []byte
		opts      crypto.SignerOpts
		requested string
		supported string
	}{
		{
			"RSA PSS", signerTestRSA, sha256Digest,
			&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256},
			"RSA-PSS", "PKCS#1 v1.5 with SHA-256",
		},
		{"RSA wrong hash", signerTestRSA, sha512Digest, crypto.SHA512, "SHA-512", "PKCS#1 v1.5 with SHA-256"},
		{"RSA zero hash", signerTestRSA, sha256Digest, crypto.Hash(0), "no hash", "PKCS#1 v1.5 with SHA-256"},
		{"RSA nil options", signerTestRSA, sha256Digest, nil, "no hash", "PKCS#1 v1.5 with SHA-256"},
		{"RSA wrong digest length", signerTestRSA, sha256Digest[:20], crypto.SHA256, "20-byte digest", "32-byte digest"},
		{"P-256 wrong hash", signerTestP256, sha384Digest, crypto.SHA384, "SHA-384", "ECDSA with SHA-256"},
		{"P-256 wrong digest length", signerTestP256, sha384Digest, crypto.SHA256, "48-byte digest", "32-byte digest"},
		{"P-384 wrong hash", signerTestP384, sha256Digest, crypto.SHA256, "SHA-256", "ECDSA with SHA-384"},
		{"P-384 wrong digest length", signerTestP384, sha256Digest, crypto.SHA384, "32-byte digest", "48-byte digest"},
		{"P-521 wrong hash", signerTestP521, sha256Digest, crypto.SHA256, "SHA-256", "ECDSA with SHA-512"},
		{"Ed25519 with a hash", signerTestEd25519, sha512Digest, crypto.SHA512, "SHA-512", "Ed25519 with no hash"},
		{
			"Ed25519ph", signerTestEd25519, sha512Digest,
			&ed25519.Options{Hash: crypto.SHA512},
			"SHA-512", "Ed25519 with no hash",
		},
		{
			"Ed25519ctx", signerTestEd25519, message,
			&ed25519.Options{Context: "a context"},
			"context", "Ed25519 with no hash",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sig, err := signers[tt.keyID].Sign(rand.Reader, tt.digest, tt.opts)
			require.Error(t, err)
			assert.Nil(t, sig)

			var qbErr *dberrors.QBError
			require.True(t, errors.As(err, &qbErr), "got %T", err)
			assert.Equal(t, dberrors.ErrInvalidInput, qbErr.Code, "got %v", err)
			var optsErr *UnsupportedSignerOptionsError
			require.True(t, errors.As(err, &optsErr), "got %v", err)
			assert.Contains(t, err.Error(), tt.requested)
			assert.Contains(t, err.Error(), tt.supported)
		})
	}
}

// TestCheckSignerOptions_UnknownAlgorithm proves an algorithm the signer
// layer does not know is refused by name.
func TestCheckSignerOptions_UnknownAlgorithm(t *testing.T) {
	err := checkSignerOptions("other", make([]byte, 32), crypto.SHA256)
	var optsErr *UnsupportedSignerOptionsError
	require.True(t, errors.As(err, &optsErr), "got %v", err)
	assert.Empty(t, optsErr.Supported)
	assert.Contains(t, err.Error(), `"other"`)
}
