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

package iam

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// interleavingKVStore is a concurrency-safe KV store with the guarded create
// and swap, standing in for the one store that independent servers share. It
// rejects an unconditional Put to a home-realm routing key, so a registration
// that binds a name by read-then-write (whatever lock it holds in its own
// process) fails here instead of depending on a lucky interleaving.
type interleavingKVStore struct {
	interfaces.KVStore
	mu        sync.Mutex
	data      map[string][]byte
	unguarded []string
}

func newInterleavingKVStore() *interleavingKVStore {
	return &interleavingKVStore{KVStore: newMockKVStore(), data: make(map[string][]byte)}
}

func (s *interleavingKVStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	v, ok := s.data[key]
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("key not found: %s", key)
	}
	return append([]byte(nil), v...), nil
}

func (s *interleavingKVStore) Put(_ context.Context, key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.HasPrefix(key, KeyPrefixHRDDomain) || strings.HasPrefix(key, KeyPrefixHRDHost) {
		s.unguarded = append(s.unguarded, key)
		return fmt.Errorf("unconditional put to routing key %s refused", key)
	}
	s.data[key] = append([]byte(nil), value...)
	return nil
}

func (s *interleavingKVStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	return nil
}

func (s *interleavingKVStore) PutIfAbsent(_ context.Context, key string, value []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data[key]; ok {
		return false, nil
	}
	s.data[key] = append([]byte(nil), value...)
	return true, nil
}

func (s *interleavingKVStore) CompareAndSwap(_ context.Context, key string, expected, next []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	held, ok := s.data[key]
	if !ok || !bytes.Equal(held, expected) {
		return false, nil
	}
	s.data[key] = append([]byte(nil), next...)
	return true, nil
}

func (s *interleavingKVStore) value(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.data[key])
}

// runConcurrentRegistrations starts n tenants behind a barrier, each
// registering the same name through its own directory (as independent
// servers do) over one shared store, and checks that exactly one is bound.
func runConcurrentRegistrations(t *testing.T, register func(*HomeRealmDirectory, string) error, key string) {
	t.Helper()
	const n = 16
	store := newInterleavingKVStore()
	dirs := make([]*HomeRealmDirectory, n)
	for i := range dirs {
		dir, err := NewHomeRealmDirectory(store)
		if err != nil {
			t.Fatalf("NewHomeRealmDirectory: %v", err)
		}
		dirs[i] = dir
	}

	start := make(chan struct{})
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = register(dirs[i], fmt.Sprintf("tenant-%02d", i))
		}(i)
	}
	close(start)
	wg.Wait()

	owner := store.value(key)
	winners := 0
	for i, e := range errs {
		tenant := fmt.Sprintf("tenant-%02d", i)
		if e == nil {
			winners++
			if tenant != owner {
				t.Errorf("%s registered without error but the stored owner is %q", tenant, owner)
			}
			continue
		}
		var conflict *HRDConflictError
		if !errors.As(e, &conflict) {
			t.Errorf("%s: got error %v, want *HRDConflictError", tenant, e)
			continue
		}
		if conflict.Owner != owner {
			t.Errorf("%s: conflict names owner %q, want %q", tenant, conflict.Owner, owner)
		}
	}
	if winners != 1 {
		t.Errorf("got %d successful registrations, want exactly 1 (stored owner %q)", winners, owner)
	}

	// The owner re-registering, through a directory of another server, is
	// idempotent.
	if err := register(dirs[0], owner); err != nil {
		t.Errorf("owner %q re-registering: got %v, want nil", owner, err)
	}
	if got := store.value(key); got != owner {
		t.Errorf("after owner re-registration the stored owner is %q, want %q", got, owner)
	}
	if len(store.unguarded) != 0 {
		t.Errorf("registration wrote routing keys with an unconditional Put: %v", store.unguarded)
	}
}

func TestHomeRealmRegisterDomainIsCreateIfAbsent(t *testing.T) {
	ctx := context.Background()
	runConcurrentRegistrations(t, func(dir *HomeRealmDirectory, tenant string) error {
		return dir.RegisterDomain(ctx, tenant, "Shared.Example.com")
	}, hrdDomainKey("shared.example.com"))
}

func TestHomeRealmRegisterHostIsCreateIfAbsent(t *testing.T) {
	ctx := context.Background()
	runConcurrentRegistrations(t, func(dir *HomeRealmDirectory, tenant string) error {
		return dir.RegisterHost(ctx, tenant, "login.shared.example.com")
	}, hrdHostKey("login.shared.example.com"))
}
