// Package file provides go-xkms's file-storage backend for go-quicbaas key
// stores, with a listing that a concurrent write in this process cannot fail.
//
// go-xkms's file store (over the go-qrdb file engine at the pinned release)
// writes a value to a dot-prefixed temp file in the key's directory and
// renames it into place. Its List walks the whole store and fails on any
// per-entry error, so a rename that lands between the walk's directory read
// and its lstat of the temp file makes the whole listing fail with ENOENT
// (#3462). A key creation lists the store while other creations write their
// records, so two concurrent creations could fail one of them.
//
// The Store returned by New shares one lock per store directory: every write
// holds it shared, and List and Scan hold it exclusively, so no temp file is
// created or renamed inside a walk. Writes still run concurrently with each
// other, as go-xkms orders them.
package file

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	xkmsstorage "github.com/jeremyhahn/go-xkms/pkg/storage"
	xkmsfile "github.com/jeremyhahn/go-xkms/pkg/storage/file"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// dirLocks holds the one lock of each store directory, keyed by its absolute
// path, so every Store opened over one directory in this process shares it.
var dirLocks sync.Map // map[string]*sync.RWMutex

// lockFor returns the lock of the store directory rootDir.
func lockFor(rootDir string) (*sync.RWMutex, error) {
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("file storage: resolve %q: %w", rootDir, err)
	}
	mu, _ := dirLocks.LoadOrStore(filepath.Clean(abs), &sync.RWMutex{})
	return mu.(*sync.RWMutex), nil
}

// Store is go-xkms's file storage backend whose List and Scan exclude every
// write to the same directory in this process.
type Store struct {
	inner *xkmsfile.FileStorage
	mu    *sync.RWMutex
}

// New opens the go-xkms file storage backend rooted at rootDir, creating the
// directory with 0700 permissions if it does not exist.
func New(rootDir string) (xkmssdk.StorageBackend, error) {
	mu, err := lockFor(rootDir)
	if err != nil {
		return nil, err
	}
	backend, err := xkmssdk.NewFileStorageBackend(rootDir)
	if err != nil {
		return nil, err
	}
	inner, ok := backend.(*xkmsfile.FileStorage)
	if !ok {
		return nil, fmt.Errorf("file storage: go-xkms returned %T, not *file.FileStorage", backend)
	}
	return &Store{inner: inner, mu: mu}, nil
}

// Get retrieves the value for key.
func (s *Store) Get(ctx context.Context, key string) ([]byte, error) {
	return s.inner.Get(ctx, key)
}

// Exists reports whether key is stored.
func (s *Store) Exists(ctx context.Context, key string) (bool, error) {
	return s.inner.Exists(ctx, key)
}

// Put stores value under key.
func (s *Store) Put(ctx context.Context, key string, value []byte) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.inner.Put(ctx, key, value)
}

// Delete removes key.
func (s *Store) Delete(ctx context.Context, key string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.inner.Delete(ctx, key)
}

// PutIfAbsent stores value under key only if key is not stored.
func (s *Store) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.inner.PutIfAbsent(ctx, key, value)
}

// PutIfAllAbsent stores value under key only if neither key nor any fence is
// stored.
func (s *Store) PutIfAllAbsent(ctx context.Context, key string, value []byte, fences ...string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.inner.PutIfAllAbsent(ctx, key, value, fences...)
}

// CompareAndSwap replaces the value of key with newValue only if it holds
// expected.
func (s *Store) CompareAndSwap(ctx context.Context, key string, expected, newValue []byte) (bool, []byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.inner.CompareAndSwap(ctx, key, expected, newValue)
}

// CompareAndDelete removes key only if it holds expected.
func (s *Store) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.inner.CompareAndDelete(ctx, key, expected)
}

// List returns every stored key with prefix, in sorted order. No write to
// this directory runs while it walks the store.
func (s *Store) List(ctx context.Context, prefix string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inner.List(ctx, prefix)
}

// Scan calls fn with each stored key with prefix, in sorted order, and its
// value. It lists the keys under the exclusive lock, then reads each value
// without it, so fn may write to the store; a key deleted after the listing is
// skipped. A non-nil error from fn stops the scan and is returned.
func (s *Store) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	keys, err := s.List(ctx, prefix)
	if err != nil {
		return err
	}
	for _, key := range keys {
		value, err := s.inner.Get(ctx, key)
		if errors.Is(err, xkmsstorage.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if err := fn(key, value); err != nil {
			return err
		}
	}
	return nil
}

// Close releases the backend's resources.
func (s *Store) Close() error {
	return s.inner.Close()
}
