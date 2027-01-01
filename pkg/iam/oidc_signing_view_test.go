package iam

import (
	"context"
	"errors"
	"sync"
	"testing"

	xkmsstorage "github.com/jeremyhahn/go-xkms/pkg/storage"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// laggingStorage is a storage two nodes share, each through its own view: a
// read made while peer is set gives a key written after lag as it was then.
type laggingStorage struct {
	xkmssdk.StorageBackend
	mu    sync.Mutex
	peer  bool
	lag   bool
	empty bool
	// old holds the value each key written since lag had before, nil for a
	// key that did not exist.
	old map[string][]byte
}

// Get reads key in the active view.
func (s *laggingStorage) Get(ctx context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.peer && s.empty {
		return nil, xkmsstorage.ErrNotFound
	}
	if old, written := s.old[key]; s.peer && written {
		if old == nil {
			return nil, xkmsstorage.ErrNotFound
		}
		return old, nil
	}
	return s.StorageBackend.Get(ctx, key)
}

// keep records the value key has before a write the peer's view lags behind.
func (s *laggingStorage) keep(ctx context.Context, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, kept := s.old[key]; kept || !s.lag {
		return
	}
	old, err := s.StorageBackend.Get(ctx, key)
	if err != nil {
		old = nil
	}
	s.old[key] = old
}

// Put stores value at key.
func (s *laggingStorage) Put(ctx context.Context, key string, value []byte) error {
	s.keep(ctx, key)
	return s.StorageBackend.Put(ctx, key, value)
}

// PutIfAbsent stores value at key when key holds none.
func (s *laggingStorage) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	s.keep(ctx, key)
	return s.StorageBackend.PutIfAbsent(ctx, key, value)
}

// setLag makes the peer's view stop at the present state, or catch up.
func (s *laggingStorage) setLag(lag bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lag, s.old = lag, map[string][]byte{}
}

// setEmpty makes the peer's view hold no key at all, or catch up.
func (s *laggingStorage) setEmpty(empty bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.empty = empty
}

// asPeer runs f with the reads in the peer's view.
func (s *laggingStorage) asPeer(f func()) {
	set := func(peer bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.peer = peer
	}
	set(true)
	defer set(false)
	f()
}

// TestOIDCProvider_PeerViewOfARotationCatchesUp proves what a node answers a
// token of the version another node rotated to while its own view of the
// store lacks parts of it, and that it verifies the token as soon as its view
// caught up. A read that shows a state without the key makes the key ID
// unknown; a read that fails makes the keys unavailable.
func TestOIDCProvider_PeerViewOfARotationCatchesUp(t *testing.T) {
	for name, tc := range map[string]struct {
		lagKeys, lagRecords, empty bool
		unavailable                bool
	}{
		"view from before the rotation":   {lagKeys: true, lagRecords: true},
		"key without its version record":  {lagRecords: true},
		"version record without its key":  {lagKeys: true, unavailable: true},
		"neither a version record or key": {empty: true, unavailable: true},
	} {
		for earlier, rotations := range map[string]int{"first rotation": 0, "second rotation": 1} {
			t.Run(name+"/"+earlier, func(t *testing.T) {
				keys, records := setupRereadStores(t)
				keyView := &laggingStorage{StorageBackend: keys.StorageBackend}
				recordView := &laggingStorage{StorageBackend: records.StorageBackend}
				keys.StorageBackend, records.StorageBackend = keyView, recordView
				asPeer := func(f func()) { keyView.asPeer(func() { recordView.asPeer(f) }) }

				a := newSigningNodeOn(t, "", rereadSigningBackend)
				for range rotations {
					if err := a.global.Rotate(); err != nil {
						t.Fatalf("earlier rotation: %v", err)
					}
				}
				b := newSigningNodeOn(t, "", rereadSigningBackend)
				held := b.global.load()

				keyView.setLag(tc.lagKeys)
				recordView.setLag(tc.lagRecords)
				keyView.setEmpty(tc.empty)
				recordView.setEmpty(tc.empty)
				if err := a.global.Rotate(); err != nil {
					t.Fatalf("A rotate: %v", err)
				}
				tok := a.mint(t, "ordinary-tenant")

				asPeer(func() {
					err := verifyOn(b, tok)
					unavailable := errors.As(err, new(*UnknownKIDRefreshError))
					unknown := errors.As(err, new(*UnknownKeyIDError))
					if unavailable != tc.unavailable || unknown == tc.unavailable {
						t.Fatalf("B on its late view: %v, want unavailable %v", err, tc.unavailable)
					}
					if b.global.load() != held {
						t.Fatal("B's late view replaced its keys")
					}
				})

				for _, view := range []*laggingStorage{keyView, recordView} {
					view.setLag(false)
					view.setEmpty(false)
				}
				asPeer(func() {
					if err := verifyOn(b, tok); err != nil {
						t.Fatalf("B once its view caught up: %v", err)
					}
				})
			})
		}
	}
}
