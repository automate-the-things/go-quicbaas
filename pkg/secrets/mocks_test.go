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

package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"strings"
	"sync"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// testMockSecretsEncryptor implements interfaces.SecretsEncryptor for testing.
type testMockSecretsEncryptor struct {
	mu                      sync.RWMutex
	keys                    map[string][]byte // keyIdentifier -> key material
	encryptFn               func(ctx context.Context, keyIdentifier string, plaintext []byte, opts *interfaces.EncryptOptions) (*interfaces.EncryptedBlob, error)
	decryptFn               func(ctx context.Context, blob *interfaces.EncryptedBlob) ([]byte, error)
	validateKeyIdentifierFn func(ctx context.Context, keyIdentifier string) error
	encryptionCounter       int
	decryptionCounter       int
}

func newTestMockSecretsEncryptor() *testMockSecretsEncryptor {
	enc := &testMockSecretsEncryptor{
		keys: make(map[string][]byte),
	}

	// Add default global DEK (32 bytes for AES-256)
	globalKey := make([]byte, 32)
	for i := range globalKey {
		globalKey[i] = byte(i)
	}
	enc.keys[string(DEKIDGlobal)] = globalKey

	return enc
}

func (m *testMockSecretsEncryptor) Encrypt(ctx context.Context, keyIdentifier string, plaintext []byte, opts *interfaces.EncryptOptions) (*interfaces.EncryptedBlob, error) {
	if m.encryptFn != nil {
		return m.encryptFn(ctx, keyIdentifier, plaintext, opts)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.encryptionCounter++

	// Get key material
	key, ok := m.keys[keyIdentifier]
	if !ok {
		return nil, interfaces.ErrKeyNotFound
	}

	// Set defaults
	algorithm := interfaces.DefaultAlgorithm
	var aad []byte
	if opts != nil {
		if opts.Algorithm != "" {
			algorithm = opts.Algorithm
		}
		aad = opts.AAD
	}

	// Perform AES-GCM encryption
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, &dberrors.WrappedMessageError{Message: "failed to create cipher", Cause: err}
	}

	// Random-nonce GCM (FIPS 140-approved): output is nonce(12) || ciphertext || tag
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, &dberrors.WrappedMessageError{Message: "failed to create GCM", Cause: err}
	}

	// Encrypt under a fresh random nonce
	nonce, ciphertext, tag := sealRandomNonce(gcm, plaintext, aad)

	blob := &interfaces.EncryptedBlob{
		KeyIdentifier: keyIdentifier,
		KeyVersion:    1,
		Algorithm:     algorithm,
		Nonce:         nonce,
		Ciphertext:    ciphertext,
		Tag:           tag,
		AAD:           aad,
		EncryptedAt:   time.Now().UTC(),
	}

	return blob, nil
}

func (m *testMockSecretsEncryptor) Decrypt(ctx context.Context, blob *interfaces.EncryptedBlob) ([]byte, error) {
	if m.decryptFn != nil {
		return m.decryptFn(ctx, blob)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.decryptionCounter++

	// Validate blob
	if err := blob.Validate(); err != nil {
		return nil, err
	}

	// Get key material
	key, ok := m.keys[blob.KeyIdentifier]
	if !ok {
		return nil, interfaces.ErrKeyNotFound
	}

	// Perform AES-GCM decryption
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, &dberrors.WrappedMessageError{Message: "failed to create cipher", Cause: err}
	}

	// Random-nonce GCM (FIPS 140-approved) reads the nonce from the front
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, &dberrors.WrappedMessageError{Message: "failed to create GCM", Cause: err}
	}

	// Decrypt
	plaintext, err := openRandomNonce(gcm, blob.Nonce, blob.Ciphertext, blob.Tag, blob.AAD)
	if err != nil {
		return nil, &dberrors.WrappedMessageError{Message: "decryption failed", Cause: err}
	}

	return plaintext, nil
}

func (m *testMockSecretsEncryptor) ValidateKeyIdentifier(ctx context.Context, keyIdentifier string) error {
	if m.validateKeyIdentifierFn != nil {
		return m.validateKeyIdentifierFn(ctx, keyIdentifier)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, ok := m.keys[keyIdentifier]; !ok {
		return interfaces.ErrKeyNotFound
	}

	return nil
}

// AddKey adds a key to the mock encryptor for testing.
func (m *testMockSecretsEncryptor) AddKey(keyIdentifier string, key []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keys[keyIdentifier] = key
}

// testMockKVStore implements interfaces.KVStore for testing.
// This is a shared mock to avoid redeclaration errors.
type testMockKVStore struct {
	mu       sync.RWMutex
	data     map[string][]byte
	putFn    func(ctx context.Context, key string, value []byte) error
	getFn    func(ctx context.Context, key string) ([]byte, error)
	deleteFn func(ctx context.Context, key string) error
	scanFn   func(ctx context.Context, prefix string, fn func(key string, value []byte) error) error
	listFn   func(ctx context.Context, prefix string) ([]string, error)
}

func newTestMockKVStore() *testMockKVStore {
	return &testMockKVStore{
		data: make(map[string][]byte),
	}
}

func (m *testMockKVStore) Put(ctx context.Context, key string, value []byte) error {
	if m.putFn != nil {
		return m.putFn(ctx, key, value)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = value
	return nil
}

func (m *testMockKVStore) Get(ctx context.Context, key string) ([]byte, error) {
	if m.getFn != nil {
		return m.getFn(ctx, key)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()
	if val, ok := m.data[key]; ok {
		return val, nil
	}
	return nil, ErrSecretNotFound
}

func (m *testMockKVStore) Delete(ctx context.Context, key string) error {
	if m.deleteFn != nil {
		return m.deleteFn(ctx, key)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

func (m *testMockKVStore) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	if m.scanFn != nil {
		return m.scanFn(ctx, prefix, fn)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	for k, v := range m.data {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			if err := fn(k, v); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *testMockKVStore) List(ctx context.Context, prefix string) ([]string, error) {
	if m.listFn != nil {
		return m.listFn(ctx, prefix)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	var keys []string
	for k := range m.data {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

func (m *testMockKVStore) Exists(ctx context.Context, key string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.data[key]
	return ok, nil
}

// testMockLogger implements interfaces.Logger for testing.
// This is a shared mock to avoid redeclaration errors.
type testMockLogger struct {
	mu      sync.Mutex
	entries []string
}

func newTestMockLogger() *testMockLogger {
	return &testMockLogger{
		entries: make([]string, 0),
	}
}

func (l *testMockLogger) Debug(msg string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, "DEBUG: "+msg)
}

func (l *testMockLogger) Debugf(format string, args ...interface{}) {
	l.Debug(format)
}

func (l *testMockLogger) Info(msg string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, "INFO: "+msg)
}

func (l *testMockLogger) Infof(format string, args ...interface{}) {
	l.Info(format)
}

func (l *testMockLogger) Warn(msg string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, "WARN: "+msg)
}

func (l *testMockLogger) Warnf(format string, args ...interface{}) {
	l.Warn(format)
}

func (l *testMockLogger) Error(msg string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, "ERROR: "+msg)
}

func (l *testMockLogger) Errorf(format string, args ...interface{}) {
	l.Error(format)
}

func (l *testMockLogger) Fatal(msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, "FATAL: "+msg)
}

func (l *testMockLogger) Fatalf(format string, args ...interface{}) {
	l.Fatal(format)
}

func (l *testMockLogger) WithField(key string, value interface{}) interfaces.Logger {
	return l
}

func (l *testMockLogger) WithFields(fields map[string]interface{}) interfaces.Logger {
	return l
}

func (l *testMockLogger) WithError(err error) interfaces.Logger {
	return l
}
