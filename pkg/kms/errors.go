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

import "errors"

// Sentinel errors for KMS operations.
var (
	// ErrReservedKeyName indicates a key name that reads as an encoded tenant key ID.
	ErrReservedKeyName = errors.New("key name is reserved: it reads as an encoded tenant key ID")

	// ErrKeyIDEmpty indicates a keyID parameter is empty.
	ErrKeyIDEmpty = errors.New("keyID cannot be empty")

	// ErrInvalidKeyID is returned when a key ID cannot be mapped to a backend key name.
	ErrInvalidKeyID = errors.New("invalid key ID")

	// ErrKeyAttributesNil indicates key attributes are nil.
	ErrKeyAttributesNil = errors.New("key attributes cannot be nil")

	// ErrKeyCNEmpty indicates key common name is empty.
	ErrKeyCNEmpty = errors.New("key CN (common name) cannot be empty")

	// ErrKeyMaterialEmpty indicates key material is empty.
	ErrKeyMaterialEmpty = errors.New("key material cannot be empty")

	// ErrMaterialEmpty indicates material parameter is empty.
	ErrMaterialEmpty = errors.New("material cannot be empty")

	// ErrMetadataNil indicates metadata is nil.
	ErrMetadataNil = errors.New("metadata cannot be nil")

	// ErrMetadataTypeMismatch indicates metadata is not the expected type.
	ErrMetadataTypeMismatch = errors.New("metadata must be *KeyMetadata")

	// ErrKeyIDRequired indicates key_id is required.
	ErrKeyIDRequired = errors.New("key_id is required")

	// ErrOptionsNil indicates options are nil.
	ErrOptionsNil = errors.New("options cannot be nil")

	// ErrConfigNil indicates config is nil.
	ErrConfigNil = errors.New("config cannot be nil")

	// ErrRegistryRequired indicates a registry is required.
	ErrRegistryRequired = errors.New("Registry is required; use BackendFactory to create and populate the registry")

	// ErrRegistryEmpty indicates the registry must contain at least one backend.
	ErrRegistryEmpty = errors.New("Registry must contain at least one backend")

	// ErrRegistryUnavailable indicates the registry is not available.
	ErrRegistryUnavailable = errors.New("registry not available")

	// ErrNoBackendAvailable indicates no available backend for the operation.
	ErrNoBackendAvailable = errors.New("no available backend for operation")

	// ErrNoFailoverBackends indicates no backends available for failover.
	ErrNoFailoverBackends = errors.New("no backends available for failover")

	// ErrPlaintextEmpty indicates plaintext is empty.
	ErrPlaintextEmpty = errors.New("plaintext cannot be empty")

	// ErrCiphertextEmpty indicates ciphertext is empty.
	ErrCiphertextEmpty = errors.New("ciphertext cannot be empty")

	// ErrDigestEmpty indicates digest is empty.
	ErrDigestEmpty = errors.New("digest cannot be empty")

	// ErrPSSNotSupported indicates the backend or key cannot produce an RSA-PSS signature.
	ErrPSSNotSupported = errors.New("RSA-PSS signing is not supported")

	// ErrPSSSaltLength indicates an RSA-PSS salt length that is neither 0,
	// positive nor -1 (automatic).
	ErrPSSSaltLength = errors.New("invalid RSA-PSS salt length")

	// ErrPSSDigestLength indicates an RSA-PSS digest whose length is not the
	// size of the named hash.
	ErrPSSDigestLength = errors.New("RSA-PSS digest length does not match the hash")

	// ErrPSSHash indicates an RSA-PSS hash other than SHA-256, SHA-384 or
	// SHA-512.
	ErrPSSHash = errors.New("unsupported RSA-PSS hash")

	// ErrSignatureEmpty indicates signature is empty.
	ErrSignatureEmpty = errors.New("signature cannot be empty")

	// ErrKeyBytesPositive indicates keyBytes must be positive.
	ErrKeyBytesPositive = errors.New("keyBytes must be positive")

	// ErrInvalidCiphertextKeyVersion indicates a ciphertext's key version metadata is not a positive integer.
	ErrInvalidCiphertextKeyVersion = errors.New("ciphertext key version is invalid")

	// ErrVersionNameTaken indicates the name of a key's next version is taken by another key.
	ErrVersionNameTaken = errors.New("key version name is taken by another key")
)

// UnsupportedSignerOptionsError indicates that the options or the digest
// passed to a KMS signer ask for a signature the signer does not make.
type UnsupportedSignerOptionsError struct {
	// Requested describes what the caller asked for.
	Requested string

	// Supported describes the signature the key's signer makes. It is empty
	// when the signer's own algorithm is unknown.
	Supported string
}

// Error implements the error interface.
func (e *UnsupportedSignerOptionsError) Error() string {
	if e.Supported == "" {
		return "kms signer does not support " + e.Requested
	}
	return "kms signer does not support " + e.Requested + ": this key signs " + e.Supported
}
