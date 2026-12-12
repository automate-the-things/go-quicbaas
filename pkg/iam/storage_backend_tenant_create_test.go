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
