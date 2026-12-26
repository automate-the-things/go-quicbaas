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

package server

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/jeremyhahn/go-qrdb/pkg/dek"
	"github.com/jeremyhahn/go-qrdb/pkg/keywrap"
	"github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// sealedKeyWrapProviderID names the key-wrap provider whose key-encrypting
// keys are records in the barrier-sealed system store. Stored in every
// keyring envelope it wraps.
const sealedKeyWrapProviderID = "quicbaas-sealed"

// sealedKEKPrefix is the system-store key prefix of the key-encrypting keys,
// one per key reference.
const sealedKEKPrefix = "keywrap/kek/"

// sealedKEKSize is the AES-256 key-encrypting key length.
const sealedKEKSize = 32

// errSealedKEKStoreNotAtomic reports a system store that cannot decide the
// create of a key-encrypting key, so two nodes could mint different ones.
var errSealedKEKStoreNotAtomic = errors.New("sealed key wrap: the system store cannot guard the create of a key-encrypting key")

// errSealedKEKMalformed reports a stored key-encrypting key of the wrong size.
var errSealedKEKMalformed = errors.New("sealed key wrap: stored key-encrypting key is malformed")

// sealedKeyWrapProvider wraps the tenant DEK keyring's keys under
// key-encrypting keys kept as records in the node's barrier-sealed system
// store. No key file exists: at rest a key-encrypting key is protected by the
// barrier seal (and by the TPM or PKCS#11 device when the seal uses one), and
// while the barrier is sealed the store, hence every wrap and unwrap, is
// unavailable. go-qrdb ships only a key-file provider and go-xkms none, so
// this server supplies its own.
type sealedKeyWrapProvider struct {
	// system resolves the system tenant's store.
	system dek.StoreResolver
}

var _ keywrap.Provider = (*sealedKeyWrapProvider)(nil)

// ProviderID implements keywrap.Provider.
func (p *sealedKeyWrapProvider) ProviderID() string { return sealedKeyWrapProviderID }

// Wrap implements keywrap.Provider. The key-encrypting key for keyRef is
// created on first use.
func (p *sealedKeyWrapProvider) Wrap(ctx context.Context, keyRef string, plain []byte) ([]byte, error) {
	kek, err := p.kek(ctx, keyRef, true)
	if err != nil {
		return nil, &keywrap.WrapFailedError{Err: err}
	}
	aead, err := sealedAEAD(kek)
	if err != nil {
		return nil, &keywrap.WrapFailedError{Err: err}
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, &keywrap.WrapFailedError{Err: err}
	}
	return aead.Seal(nonce, nonce, plain, []byte(keyRef)), nil
}

// Unwrap implements keywrap.Provider. A missing key-encrypting key, a wrong
// one and tampered bytes all answer *keywrap.UnwrapFailedError.
func (p *sealedKeyWrapProvider) Unwrap(ctx context.Context, keyRef string, wrapped []byte) ([]byte, error) {
	kek, err := p.kek(ctx, keyRef, false)
	if err != nil {
		return nil, err
	}
	if kek == nil {
		return nil, &keywrap.UnwrapFailedError{}
	}
	aead, err := sealedAEAD(kek)
	if err != nil {
		return nil, &keywrap.UnwrapFailedError{}
	}
	if len(wrapped) < aead.NonceSize() {
		return nil, &keywrap.UnwrapFailedError{}
	}
	nonce, sealed := wrapped[:aead.NonceSize()], wrapped[aead.NonceSize():]
	plain, err := aead.Open(nil, nonce, sealed, []byte(keyRef))
	if err != nil {
		return nil, &keywrap.UnwrapFailedError{}
	}
	return plain, nil
}

// kek reads the key-encrypting key for keyRef from the sealed system store,
// creating it when create is set and none exists. With create unset a missing
// key answers nil.
func (p *sealedKeyWrapProvider) kek(ctx context.Context, keyRef string, create bool) ([]byte, error) {
	if keyRef == "" {
		return nil, fmt.Errorf("sealed key wrap: %w", dek.ErrInvalidInput)
	}
	store, err := p.system.Resolve(ctx, qrdbsdk.SystemTenantID)
	if err != nil {
		return nil, fmt.Errorf("sealed key wrap: resolve the system store: %w", err)
	}
	key := sealedKEKPrefix + keyRef
	if existing, found, err := readSealedKEK(ctx, store, key); err != nil || found || !create {
		return existing, err
	}
	atomic, ok := store.(kvstore.AtomicKVStore)
	if !ok {
		return nil, errSealedKEKStoreNotAtomic
	}
	fresh := make([]byte, sealedKEKSize)
	if _, err := rand.Read(fresh); err != nil {
		return nil, err
	}
	stored, err := atomic.PutIfAbsent(ctx, key, fresh)
	if err != nil {
		return nil, fmt.Errorf("sealed key wrap: store the key-encrypting key: %w", err)
	}
	if stored {
		return fresh, nil
	}
	// Another writer created it first: use theirs.
	existing, found, err := readSealedKEK(ctx, store, key)
	if err == nil && !found {
		err = errSealedKEKMalformed
	}
	return existing, err
}

// readSealedKEK reads one key-encrypting key; a missing record is not an
// error.
func readSealedKEK(ctx context.Context, store kvstore.KVStore, key string) ([]byte, bool, error) {
	exists, err := store.Exists(ctx, key)
	if err != nil {
		return nil, false, fmt.Errorf("sealed key wrap: read the key-encrypting key: %w", err)
	}
	if !exists {
		return nil, false, nil
	}
	value, err := store.Get(ctx, key)
	if err != nil {
		return nil, false, fmt.Errorf("sealed key wrap: read the key-encrypting key: %w", err)
	}
	if len(value) != sealedKEKSize {
		return nil, false, errSealedKEKMalformed
	}
	return value, true, nil
}

func sealedAEAD(kek []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// nodeStoreResolver resolves a tenant's store through the hosted node's
// tenant store resolver at call time, so a keyring built before the node
// starts follows the node it is given to.
type nodeStoreResolver struct {
	server *Server
}

// errNodeStoreResolverUnavailable reports a node with no tenant store
// resolver (absent, or sealed).
var errNodeStoreResolverUnavailable = errors.New("tenant store resolver unavailable: the node is absent or sealed")

// Resolve implements dek.StoreResolver.
func (r nodeStoreResolver) Resolve(ctx context.Context, tenantID string) (kvstore.KVStore, error) {
	node := r.server.getQRDBNode()
	if node == nil {
		return nil, errNodeStoreResolverUnavailable
	}
	svcs := node.Services()
	if svcs == nil || svcs.StoreResolver == nil {
		return nil, errNodeStoreResolverUnavailable
	}
	return svcs.StoreResolver.Resolve(ctx, tenantID)
}

// newSealedDEKKeyring is the tenant DEK keyring the node serves: go-qrdb's
// keyring, its keys wrapped by the sealed key-wrap provider.
func (s *Server) newSealedDEKKeyring() (*dek.Keyring, error) {
	resolver := nodeStoreResolver{server: s}
	return dek.NewKeyring(resolver,
		dek.WithKeyWrapProvider(&sealedKeyWrapProvider{system: resolver}),
		dek.WithProviderID(sealedKeyWrapProviderID))
}
