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

package distribution_test

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
)

// fakeKMS is an in-memory ociregistry.KMSClient: each key is an AES-256
// key the fake holds, and Encrypt seals with AES-GCM bound to the
// caller's context, so the wire fixtures run with encryption by default
// on, as a node does.
type fakeKMS struct {
	mu   sync.Mutex
	keys map[string][]byte
}

func newFakeKMS() *fakeKMS { return &fakeKMS{keys: make(map[string][]byte)} }

func (k *fakeKMS) GenerateKey(_ context.Context, name, algorithm string, _ []string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, ok := k.keys[name]; ok {
		return "", ociregistry.KeyAlreadyExistsError{KeyID: name}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return "", err
	}
	k.keys[name] = key
	return name, nil
}

func (k *fakeKMS) GetKey(_ context.Context, keyID string) (*ociregistry.KeyInfo, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, ok := k.keys[keyID]; !ok {
		return nil, ociregistry.KeyNotFoundError{KeyID: keyID}
	}
	return &ociregistry.KeyInfo{KeyID: keyID, Name: keyID, Algorithm: ociregistry.DefaultKeyAlgorithm, CreatedAt: time.Now().UTC()}, nil
}

func (k *fakeKMS) aead(keyID string) (cipher.AEAD, error) {
	k.mu.Lock()
	key, ok := k.keys[keyID]
	k.mu.Unlock()
	if !ok {
		return nil, ociregistry.KeyNotFoundError{KeyID: keyID}
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (k *fakeKMS) Encrypt(_ context.Context, keyID string, plaintext, aad []byte) ([]byte, int, error) {
	gcm, err := k.aead(keyID)
	if err != nil {
		return nil, 0, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, 0, err
	}
	return gcm.Seal(nonce, nonce, plaintext, aad), 1, nil
}

func (k *fakeKMS) Decrypt(_ context.Context, keyID string, ciphertext, aad []byte) ([]byte, error) {
	gcm, err := k.aead(keyID)
	if err != nil {
		return nil, err
	}
	if len(ciphertext) < gcm.NonceSize() {
		return nil, ociregistry.KeyNotFoundError{KeyID: keyID}
	}
	n := gcm.NonceSize()
	return gcm.Open(nil, ciphertext[:n], ciphertext[n:], aad)
}

// GenerateDataKey mirrors the platform DEK service: a fresh key wrapped
// under the KEK with no additional authenticated data.
func (k *fakeKMS) GenerateDataKey(ctx context.Context, keyID string) ([]byte, []byte, error) {
	dek := make([]byte, ociregistry.DEKSize)
	if _, err := rand.Read(dek); err != nil {
		return nil, nil, err
	}
	wrapped, _, err := k.Encrypt(ctx, keyID, dek, nil)
	if err != nil {
		return nil, nil, err
	}
	return dek, wrapped, nil
}
