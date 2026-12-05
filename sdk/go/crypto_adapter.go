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

package quicbaas

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	stderrors "errors"
	"io"
	"strconv"
	"sync"

	sdkcrypto "github.com/jeremyhahn/go-quicbaas/sdk/go/client/crypto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/kms"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

// Compile-time interface assertions.
var (
	_ crypto.Signer    = (*QuicBaaSSigner)(nil)
	_ crypto.Decrypter = (*QuicBaaSDecrypter)(nil)
)

// hashToAlgorithm maps crypto.Hash values to the SDK's HashAlgorithm type
// using map-based dispatch for O(1) lookup.
var hashToAlgorithm = map[crypto.Hash]sdkcrypto.HashAlgorithm{
	crypto.SHA256: sdkcrypto.HashSHA256,
	crypto.SHA384: sdkcrypto.HashSHA384,
	crypto.SHA512: sdkcrypto.HashSHA512,
}

// ErrSignerKeyFetch indicates a failure to fetch the public key for a signer.
type ErrSignerKeyFetch struct {
	KeyID string
	Err   error
}

// Error implements the error interface.
func (e *ErrSignerKeyFetch) Error() string {
	return "quicbaas signer: failed to fetch public key for key " + e.KeyID + ": " + e.Err.Error()
}

// Unwrap returns the underlying error.
func (e *ErrSignerKeyFetch) Unwrap() error {
	return e.Err
}

// ErrSignerSign indicates a failure during a signing operation.
type ErrSignerSign struct {
	KeyID string
	Err   error
}

// Error implements the error interface.
func (e *ErrSignerSign) Error() string {
	return "quicbaas signer: signing failed for key " + e.KeyID + ": " + e.Err.Error()
}

// Unwrap returns the underlying error.
func (e *ErrSignerSign) Unwrap() error {
	return e.Err
}

// ErrSignerUnsupportedHash indicates that the requested hash algorithm is not supported.
type ErrSignerUnsupportedHash struct {
	Hash crypto.Hash
}

// Error implements the error interface.
func (e *ErrSignerUnsupportedHash) Error() string {
	return "quicbaas signer: unsupported hash algorithm: " + e.Hash.String()
}

// ErrSignerPSSSaltLength is returned by QuicBaaSSigner.Sign when the
// *rsa.PSSOptions salt length cannot be sent: a negative value other than
// rsa.PSSSaltLengthAuto or rsa.PSSSaltLengthEqualsHash.
type ErrSignerPSSSaltLength struct {
	SaltLength int
}

func (e *ErrSignerPSSSaltLength) Error() string {
	return "quicbaas signer: unsupported RSA-PSS salt length " + strconv.Itoa(e.SaltLength)
}

// ErrDecrypterKeyFetch indicates a failure to fetch the public key for a decrypter.
type ErrDecrypterKeyFetch struct {
	KeyID string
	Err   error
}

// Error implements the error interface.
func (e *ErrDecrypterKeyFetch) Error() string {
	return "quicbaas decrypter: failed to fetch public key for key " + e.KeyID + ": " + e.Err.Error()
}

// Unwrap returns the underlying error.
func (e *ErrDecrypterKeyFetch) Unwrap() error {
	return e.Err
}

// ErrDecrypterDecrypt indicates a failure during a decryption operation.
type ErrDecrypterDecrypt struct {
	KeyID string
	Err   error
}

// Error implements the error interface.
func (e *ErrDecrypterDecrypt) Error() string {
	return "quicbaas decrypter: decryption failed for key " + e.KeyID + ": " + e.Err.Error()
}

// Unwrap returns the underlying error.
func (e *ErrDecrypterDecrypt) Unwrap() error {
	return e.Err
}

// ErrParsePublicKey indicates a failure to parse a DER-encoded public key.
type ErrParsePublicKey struct {
	KeyID string
	Err   error
}

// Error implements the error interface.
func (e *ErrParsePublicKey) Error() string {
	return "quicbaas: failed to parse public key for key " + e.KeyID + ": " + e.Err.Error()
}

// Unwrap returns the underlying error.
func (e *ErrParsePublicKey) Unwrap() error {
	return e.Err
}

// ErrUnsupportedKeyType indicates that the public key type returned by
// the KMS service is not supported for the requested operation.
type ErrUnsupportedKeyType struct {
	KeyID   string
	KeyType string
}

// Error implements the error interface.
func (e *ErrUnsupportedKeyType) Error() string {
	return "quicbaas: unsupported key type " + e.KeyType + " for key " + e.KeyID
}

// ErrSignatureVerification is returned by QuicBaaSSigner.Sign when the
// signature the service returned does not verify against the key's public
// key, so a wrong signature is never handed to the caller.
type ErrSignatureVerification struct {
	KeyID string
	Err   error
}

func (e *ErrSignatureVerification) Error() string {
	msg := "signature from key " + e.KeyID + " does not verify"
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *ErrSignatureVerification) Unwrap() error { return e.Err }

// QuicBaaSSigner implements crypto.Signer using a QuicBaaS-managed key.
// This enables QuicBaaS keys to be used with Go's standard library
// for TLS, x509 certificate signing, and other cryptographic operations
// that accept a crypto.Signer.
//
// An RSA-PSS signature is checked with the public key of the key version
// that made it, so the signer keeps working after the key is rotated, and
// Public() follows the key's current version once a rotation is seen.
type QuicBaaSSigner struct {
	client Client
	keyID  string

	mu        sync.RWMutex
	publicKey crypto.PublicKey
	version   int
}

// NewQuicBaaSSigner creates a new crypto.Signer backed by a QuicBaaS-managed key.
// It fetches the public key from the KMS service during construction so that
// the Public() method can return it without requiring a network call.
func NewQuicBaaSSigner(client Client, keyID string) (*QuicBaaSSigner, error) {
	publicKey, err := fetchPublicKey(client, keyID)
	if err != nil {
		return nil, &ErrSignerKeyFetch{KeyID: keyID, Err: err}
	}
	// GetPublicKey without a version returns the base key, which is version 1
	// whatever the key's current version is.
	return &QuicBaaSSigner{
		client:    client,
		keyID:     keyID,
		publicKey: publicKey,
		version:   1,
	}, nil
}

// Public returns the public key associated with this signer.
func (s *QuicBaaSSigner) Public() crypto.PublicKey {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.publicKey
}

// Sign signs digest with the QuicBaaS-managed private key.
// The rand parameter is unused because the signing operation is performed
// remotely by the QuicBaaS server. The opts parameter is used to determine
// the hash algorithm that was applied to produce the digest.
//
// An RSA-PSS signature is verified before it is returned, with the public
// key of the key version the service says signed it. When that version is
// newer than the cached one (the key was rotated), the signer caches it, so
// Public() matches what the signer now signs with.
func (s *QuicBaaSSigner) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	s.mu.RLock()
	pub, version := s.publicKey, s.version
	s.mu.RUnlock()

	req, err := signRequestForOpts(s.keyID, pub, digest, opts)
	if err != nil {
		return nil, err
	}

	resp, err := s.client.Security().Crypto().Sign(context.Background(), req)
	if err != nil {
		return nil, &ErrSignerSign{KeyID: s.keyID, Err: err}
	}

	// An RSA-PSS signature is checked against the key version that made it
	// before it is returned, with the same salt rule the request asked for.
	pss, ok := opts.(*rsa.PSSOptions)
	if !ok {
		return resp.Signature, nil
	}
	rsaPub, ok := pub.(*rsa.PublicKey)
	if !ok {
		return resp.Signature, nil
	}
	fetched := false
	if resp.KeyVersion > 0 && resp.KeyVersion != version {
		versionPub, err := fetchPublicKeyVersion(s.client, s.keyID, resp.KeyVersion)
		if err != nil {
			return nil, &ErrSignatureVerification{KeyID: s.keyID, Err: err}
		}
		rsaPub, ok = versionPub.(*rsa.PublicKey)
		if !ok {
			return nil, &ErrSignatureVerification{KeyID: s.keyID, Err: &ErrUnsupportedKeyType{KeyID: s.keyID, KeyType: publicKeyTypeName(versionPub)}}
		}
		fetched = true
	}
	verifyOpts := &rsa.PSSOptions{SaltLength: pss.SaltLength, Hash: pss.HashFunc()}
	if err := rsa.VerifyPSS(rsaPub, pss.HashFunc(), digest, resp.Signature, verifyOpts); err != nil {
		return nil, &ErrSignatureVerification{KeyID: s.keyID, Err: err}
	}
	if fetched && resp.KeyVersion > version {
		// A rotation moved the key forward; an older version never replaces
		// the cached one.
		s.mu.Lock()
		if resp.KeyVersion > s.version {
			s.publicKey, s.version = rsaPub, resp.KeyVersion
		}
		s.mu.Unlock()
	}
	return resp.Signature, nil
}

// signRequestForOpts builds the pre-hashed sign request for a crypto.Signer
// call. *rsa.PSSOptions selects RSA-PSS padding: PSSSaltLengthEqualsHash
// sends salt 0 (equal to the hash length), PSSSaltLengthAuto sends
// service.PSSSaltLengthAuto (-1) so the server's signer chooses the salt under
// its runtime policy (the hash length in FIPS mode), and a positive salt
// length is kept. PSS on a non-RSA key, whatever the salt length, and any
// other negative salt length are refused.
func signRequestForOpts(keyID string, pub crypto.PublicKey, digest []byte, opts crypto.SignerOpts) (*sdkcrypto.SignRequest, error) {
	hashAlg, ok := hashToAlgorithm[opts.HashFunc()]
	if !ok {
		return nil, &ErrSignerUnsupportedHash{Hash: opts.HashFunc()}
	}

	req := &sdkcrypto.SignRequest{
		KeyID:     keyID,
		Data:      digest,
		HashAlg:   hashAlg,
		PreHashed: true,
	}

	if pss, ok := opts.(*rsa.PSSOptions); ok {
		if _, ok := pub.(*rsa.PublicKey); !ok {
			return nil, &ErrUnsupportedKeyType{KeyID: keyID, KeyType: publicKeyTypeName(pub)}
		}
		req.Padding = service.SignaturePaddingPSS
		switch {
		case pss.SaltLength > 0:
			req.PSSSaltLength = pss.SaltLength
		case pss.SaltLength == rsa.PSSSaltLengthEqualsHash:
			req.PSSSaltLength = 0
		case pss.SaltLength == rsa.PSSSaltLengthAuto:
			req.PSSSaltLength = service.PSSSaltLengthAuto
		default:
			return nil, &ErrSignerPSSSaltLength{SaltLength: pss.SaltLength}
		}
	}

	return req, nil
}

// QuicBaaSDecrypter implements crypto.Decrypter using a QuicBaaS-managed key.
// This enables QuicBaaS keys to be used with Go's standard library for
// TLS decryption and other operations that accept a crypto.Decrypter.
type QuicBaaSDecrypter struct {
	client    Client
	keyID     string
	publicKey crypto.PublicKey
}

// NewQuicBaaSDecrypter creates a new crypto.Decrypter backed by a QuicBaaS-managed key.
// It fetches the public key from the KMS service during construction so that
// the Public() method can return it without requiring a network call.
func NewQuicBaaSDecrypter(client Client, keyID string) (*QuicBaaSDecrypter, error) {
	publicKey, err := fetchPublicKey(client, keyID)
	if err != nil {
		return nil, &ErrDecrypterKeyFetch{KeyID: keyID, Err: err}
	}

	// Verify the key type supports decryption (RSA only)
	switch publicKey.(type) {
	case *rsa.PublicKey:
		// RSA keys support decryption
	default:
		return nil, &ErrUnsupportedKeyType{
			KeyID:   keyID,
			KeyType: publicKeyTypeName(publicKey),
		}
	}

	return &QuicBaaSDecrypter{
		client:    client,
		keyID:     keyID,
		publicKey: publicKey,
	}, nil
}

// Public returns the public key associated with this decrypter.
func (d *QuicBaaSDecrypter) Public() crypto.PublicKey {
	return d.publicKey
}

// Decrypt decrypts ciphertext with the QuicBaaS-managed private key.
// The rand parameter is unused because the decryption operation is performed
// remotely by the QuicBaaS server.
func (d *QuicBaaSDecrypter) Decrypt(_ io.Reader, ciphertext []byte, _ crypto.DecrypterOpts) ([]byte, error) {
	resp, err := d.client.Security().Crypto().Decrypt(context.Background(), &sdkcrypto.DecryptRequest{
		KeyID:      d.keyID,
		Ciphertext: ciphertext,
	})
	if err != nil {
		return nil, &ErrDecrypterDecrypt{KeyID: d.keyID, Err: err}
	}

	return resp.Plaintext, nil
}

// fetchPublicKey retrieves and parses the public key for the given key ID
// from the QuicBaaS KMS service. It is the base key, version 1 of the key.
func fetchPublicKey(client Client, keyID string) (crypto.PublicKey, error) {
	resp, err := client.Security().KMS().GetPublicKey(context.Background(), keyID)
	if err != nil {
		return nil, err
	}

	parsed, err := x509.ParsePKIXPublicKey(resp.PublicKey)
	if err != nil {
		return nil, &ErrParsePublicKey{KeyID: keyID, Err: err}
	}

	return parsed, nil
}

// errNoPublicKeyVersions is returned when the KMS client cannot fetch the
// public key of a specific key version.
var errNoPublicKeyVersions = stderrors.New("kms client does not fetch public key versions")

// fetchPublicKeyVersion retrieves and parses the public key of one version
// of keyID.
func fetchPublicKeyVersion(client Client, keyID string, version int) (crypto.PublicKey, error) {
	getter, ok := client.Security().KMS().(kms.PublicKeyVersionGetter)
	if !ok {
		return nil, errNoPublicKeyVersions
	}
	resp, err := getter.GetPublicKeyVersion(context.Background(), keyID, version)
	if err != nil {
		return nil, err
	}
	parsed, err := x509.ParsePKIXPublicKey(resp.PublicKey)
	if err != nil {
		return nil, &ErrParsePublicKey{KeyID: keyID, Err: err}
	}
	return parsed, nil
}

// publicKeyTypeName returns a human-readable name for the given public key.
func publicKeyTypeName(key crypto.PublicKey) string {
	switch key.(type) {
	case *rsa.PublicKey:
		return "RSA"
	case *ecdsa.PublicKey:
		return "ECDSA"
	case ed25519.PublicKey:
		return "Ed25519"
	default:
		return "unknown"
	}
}
