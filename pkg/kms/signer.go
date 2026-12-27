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

// Package kms.
//
// This file implements crypto.Signer-compatible shims over the KMS
// service. They let callers that expect a standard-library crypto.Signer
// — e.g. x/crypto/ssh, crypto/tls — talk to KMS-resident keys without
// ever having the raw private material in memory. All Sign calls are
// forwarded to the KMS backend through KMSService.Sign.
package kms

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"fmt"
	"io"
	"strconv"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// kmsSigner is the crypto.Signer implementation returned by
// KMSService.Signer. It caches the public key on construction (fetched
// once via GetPublicKey) and forwards every Sign call to the backing
// KMSService with a well-known algorithm string derived from the key
// type.
type kmsSigner struct {
	// svc is the KMS service that owns the underlying key material.
	svc *KMSService

	// keyID identifies the stored key. KMSService.Sign routes to the
	// correct backend based on this value.
	keyID string

	// publicKey is the parsed public component, fetched once at
	// construction. Holding it locally keeps Public() allocation-free
	// in hot paths (TLS handshakes, SSH auth).
	publicKey crypto.PublicKey

	// signAlgorithm is the algorithm string passed to KMSService.Sign.
	// Derived from the public key type so we do not have to re-resolve
	// metadata on every signature.
	signAlgorithm string
}

// Public returns the public half of the key. It never returns nil on a
// successfully-constructed signer; construction would have failed at
// KMSService.Signer time if the public key could not be parsed.
func (s *kmsSigner) Public() crypto.PublicKey {
	return s.publicKey
}

// Sign signs the digest using the KMS-backed private key. The digest is
// passed to the backend as it is and is not hashed again; an Ed25519
// caller passes the message itself.
//
// The signer makes one signature form per key type: PKCS#1 v1.5 with
// SHA-256 for RSA, ECDSA with the hash of the curve (SHA-256, SHA-384 or
// SHA-512), and pure Ed25519. opts must name that form: its hash is the one
// signAlgorithm uses, zero for Ed25519, and digest has the length of that
// hash. RSA-PSS, Ed25519ph, Ed25519ctx and any other hash or digest length
// are refused with ErrInvalidInput and an *UnsupportedSignerOptionsError
// before the backend is called. Nil opts are read as a zero hash.
//
// The rand parameter is ignored: randomness is sourced by the backend.
func (s *kmsSigner) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	if s == nil || s.svc == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "kmsSigner.Sign",
			Err:  ErrSignerNotInitialized,
		}
	}
	if err := checkSignerOptions(s.signAlgorithm, digest, opts); err != nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "kmsSigner.Sign",
			Err:  err,
		}
	}
	return s.svc.Sign(context.Background(), s.keyID, digest, s.signAlgorithm)
}

// checkSignerOptions reports whether a signature made with algorithm is the
// one opts and digest ask for. The refusal is an
// *UnsupportedSignerOptionsError.
func checkSignerOptions(algorithm string, digest []byte, opts crypto.SignerOpts) error {
	want, supported := signatureForm(algorithm)
	refuse := func(requested string) error {
		return &UnsupportedSignerOptionsError{Requested: requested, Supported: supported}
	}
	if supported == "" {
		return refuse("a signature with algorithm " + strconv.Quote(algorithm))
	}

	// These two options name another signature form than their hash shows.
	switch o := opts.(type) {
	case *rsa.PSSOptions:
		return refuse("RSA-PSS")
	case *ed25519.Options:
		if o.Context != "" {
			return refuse("Ed25519 with a context")
		}
	}

	var got crypto.Hash
	if opts != nil {
		got = opts.HashFunc()
	}
	if got != want {
		if got == crypto.Hash(0) {
			return refuse("no hash")
		}
		return refuse(got.String())
	}
	// Ed25519 signs a message of any length.
	if want != crypto.Hash(0) && len(digest) != want.Size() {
		return refuse(fmt.Sprintf("a %d-byte digest", len(digest)))
	}
	return nil
}

// signatureForm returns the hash an algorithm of signAlgorithmForKey uses
// and the description of the signature it makes. The description is empty
// for any other algorithm.
func signatureForm(algorithm string) (crypto.Hash, string) {
	switch algorithm {
	case "SHA256withRSA":
		return crypto.SHA256, "PKCS#1 v1.5 with SHA-256 over a 32-byte digest"
	case "ECDSA-P256-SHA256":
		return crypto.SHA256, "ECDSA with SHA-256 over a 32-byte digest"
	case "ECDSA-P384-SHA384":
		return crypto.SHA384, "ECDSA with SHA-384 over a 48-byte digest"
	case "ECDSA-P521-SHA512":
		return crypto.SHA512, "ECDSA with SHA-512 over a 64-byte digest"
	case "Ed25519":
		return crypto.Hash(0), "Ed25519 with no hash over the message"
	default:
		return crypto.Hash(0), ""
	}
}

// Signer implements interfaces.KMSManager.Signer. It loads the stored
// public key and wraps the service in a crypto.Signer. The caller must
// supply a key ID that references an asymmetric key; symmetric keys
// have no signing identity and yield a typed error.
func (s *KMSService) Signer(ctx context.Context, keyID string) (crypto.Signer, error) {
	if s == nil {
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "KMSService.Signer",
			Err:  ErrServiceNotInitialized,
		}
	}
	if keyID == "" {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "KMSService.Signer",
			Err:  ErrKeyIDEmpty,
		}
	}

	derBytes, err := s.GetPublicKey(ctx, keyID)
	if err != nil {
		return nil, err
	}

	pub, err := x509.ParsePKIXPublicKey(derBytes)
	if err != nil {
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "KMSService.Signer",
			Err:  api.NewPublicKeyMarshalError("KMSService.Signer", err),
		}
	}

	algo, err := signAlgorithmForKey(pub)
	if err != nil {
		return nil, &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "KMSService.Signer",
			Err:  err,
		}
	}

	return &kmsSigner{
		svc:           s,
		keyID:         keyID,
		publicKey:     pub,
		signAlgorithm: algo,
	}, nil
}

// signAlgorithmForKey returns the algorithm string the KMS backend
// expects for the given public key type. The values match what
// KMSService.Sign consumes today: RSA uses SHA-256 PKCS1v15, ECDSA is
// curve-specific, and Ed25519 is pure.
func signAlgorithmForKey(pub crypto.PublicKey) (string, error) {
	switch k := pub.(type) {
	case *rsa.PublicKey:
		return "SHA256withRSA", nil
	case *ecdsa.PublicKey:
		switch k.Curve.Params().BitSize {
		case 256:
			return "ECDSA-P256-SHA256", nil
		case 384:
			return "ECDSA-P384-SHA384", nil
		case 521:
			return "ECDSA-P521-SHA512", nil
		default:
			return "", &UnsupportedCurveError{BitSize: k.Curve.Params().BitSize}
		}
	case ed25519.PublicKey:
		return "Ed25519", nil
	default:
		return "", &UnsupportedKeyTypeError{}
	}
}
