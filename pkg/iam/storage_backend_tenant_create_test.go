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

package iam

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// raceWindowKV is a KV store whose reads never see a tenant record, which is
// what a check-then-put create observes when another create of the same ID
// lands between its check and its put. Its PutIfAbsent is atomic.
type raceWindowKV struct {
	*mockKVStore
	mu sync.Mutex
}

func (k *raceWindowKV) Get(_ context.Context, _ string) ([]byte, error) {
	return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "race.get"}
}

func (k *raceWindowKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, ok := k.data[key]; ok {
		return false, nil
	}
	return true, k.mockKVStore.Put(ctx, key, value)
}

// TestBackendStorage_CreateTenantIsAtomic pins #2942: the second create of
// one tenant ID is refused even when its existence check cannot see the
// first, and the first tenant's record is never overwritten.
func TestBackendStorage_CreateTenantIsAtomic(t *testing.T) {
	ctx := context.Background()
	kv := &raceWindowKV{mockKVStore: newMockKVStore().(*mockKVStore)}
	storage := NewBackendStorage(kv)

	require.NoError(t, storage.CreateTenant(ctx, &Tenant{ID: "acme", Name: "first"}))
	err := storage.CreateTenant(ctx, &Tenant{ID: "acme", Name: "second"})
	assert.ErrorIs(t, err, ErrAlreadyExists)

	var stored Tenant
	require.NoError(t, json.Unmarshal(kv.data[tenantKey("acme")], &stored))
	assert.Equal(t, "first", stored.Name, "the second create overwrote the first tenant")
}

// Without PutIfAbsent, concurrent creates of one ID in this process still
// yield exactly one success.
func TestBackendStorage_CreateTenantSerializedWithoutPutIfAbsent(t *testing.T) {
	storage := NewBackendStorage(&lockedKV{KVStore: newMockKVStore()})
	const n = 16
	var wg sync.WaitGroup
	results := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- storage.CreateTenant(context.Background(), &Tenant{ID: "acme", Name: "x"})
		}()
	}
	wg.Wait()
	close(results)
	created := 0
	for err := range results {
		if err == nil {
			created++
		} else {
			assert.ErrorIs(t, err, ErrAlreadyExists)
		}
	}
	assert.Equal(t, 1, created)
}

// lockedKV makes the map-backed mock safe for concurrent use without adding
// a PutIfAbsent.
type lockedKV struct {
	interfaces.KVStore
	mu sync.Mutex
}

func (k *lockedKV) Get(ctx context.Context, key string) ([]byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.KVStore.Get(ctx, key)
}

func (k *lockedKV) Put(ctx context.Context, key string, value []byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.KVStore.Put(ctx, key, value)
}
