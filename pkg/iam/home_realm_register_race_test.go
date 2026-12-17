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
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// interleavingKVStore is a concurrency-safe KV store with a guarded create.
// Get yields after reading so that concurrent callers interleave between a
// read and a following write, the way independent requests do in a server.
type interleavingKVStore struct {
	interfaces.KVStore
	mu   sync.Mutex
	data map[string][]byte
}

func newInterleavingKVStore() *interleavingKVStore {
	return &interleavingKVStore{KVStore: newMockKVStore(), data: make(map[string][]byte)}
}

func (s *interleavingKVStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	v, ok := s.data[key]
	s.mu.Unlock()
	time.Sleep(time.Millisecond)
	if !ok {
		return nil, fmt.Errorf("key not found: %s", key)
	}
	return append([]byte(nil), v...), nil
}

func (s *interleavingKVStore) Put(_ context.Context, key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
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

func (s *interleavingKVStore) value(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.data[key])
}

// runConcurrentRegistrations starts n tenants behind a barrier, each
// registering the same name, and checks that exactly one is bound.
func runConcurrentRegistrations(t *testing.T, register func(*HomeRealmDirectory, string) error, key string) {
	t.Helper()
	const n = 16
	store := newInterleavingKVStore()
	dir, err := NewHomeRealmDirectory(store)
	if err != nil {
		t.Fatalf("NewHomeRealmDirectory: %v", err)
	}

	start := make(chan struct{})
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = register(dir, fmt.Sprintf("tenant-%02d", i))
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

	// The owner re-registering is idempotent.
	if err := register(dir, owner); err != nil {
		t.Errorf("owner %q re-registering: got %v, want nil", owner, err)
	}
	if got := store.value(key); got != owner {
		t.Errorf("after owner re-registration the stored owner is %q, want %q", got, owner)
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
