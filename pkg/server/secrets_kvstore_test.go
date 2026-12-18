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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// tenantRecordingStore records the tenant each call's context carries.
type tenantRecordingStore struct {
	t       *testing.T
	tenants map[string]string
}

func (r *tenantRecordingStore) record(ctx context.Context, verb string) {
	tenant, err := tenantctx.FromContext(ctx, verb)
	require.NoError(r.t, err, verb)
	r.tenants[verb] = tenant
}

func (r *tenantRecordingStore) Put(ctx context.Context, _ string, _ []byte) error {
	r.record(ctx, "Put")
	return nil
}

func (r *tenantRecordingStore) Get(ctx context.Context, _ string) ([]byte, error) {
	r.record(ctx, "Get")
	return nil, nil
}

func (r *tenantRecordingStore) Delete(ctx context.Context, _ string) error {
	r.record(ctx, "Delete")
	return nil
}

func (r *tenantRecordingStore) Scan(ctx context.Context, _ string, _ func(string, []byte) error) error {
	r.record(ctx, "Scan")
	return nil
}

func (r *tenantRecordingStore) List(ctx context.Context, _ string) ([]string, error) {
	r.record(ctx, "List")
	return nil, nil
}

// tenantRecordingGuardedStore adds the guarded verbs.
type tenantRecordingGuardedStore struct {
	tenantRecordingStore
}

func (r *tenantRecordingGuardedStore) PutIfAbsent(ctx context.Context, _ string, _ []byte) (bool, error) {
	r.record(ctx, "PutIfAbsent")
	return true, nil
}

func (r *tenantRecordingGuardedStore) CompareAndDelete(ctx context.Context, _ string, _ []byte) (bool, error) {
	r.record(ctx, "CompareAndDelete")
	return true, nil
}

func (r *tenantRecordingGuardedStore) CompareAndSwap(ctx context.Context, _ string, _, _ []byte) (bool, error) {
	r.record(ctx, "CompareAndSwap")
	return true, nil
}

// TestSystemSecretsKVStore_EveryVerbRunsAsTheSystemTenant drives every verb
// with a caller-tenant context and asserts the inner store saw the system
// tenant, so go-qrdb never sees the node's service identity reach into the
// caller's tenant.
func TestSystemSecretsKVStore_EveryVerbRunsAsTheSystemTenant(t *testing.T) {
	inner := &tenantRecordingGuardedStore{tenantRecordingStore{t: t, tenants: map[string]string{}}}
	store := newSystemSecretsKVStore(inner)
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

	require.NoError(t, store.Put(ctx, "k", []byte("v")))
	_, err := store.Get(ctx, "k")
	require.NoError(t, err)
	require.NoError(t, store.Delete(ctx, "k"))
	require.NoError(t, store.Scan(ctx, "p", func(string, []byte) error { return nil }))
	_, err = store.List(ctx, "p")
	require.NoError(t, err)

	guarded, ok := store.(secretsGuardedStore)
	require.True(t, ok, "a guarded inner store must keep its guarded verbs through the wrapper")
	_, err = guarded.PutIfAbsent(ctx, "k", []byte("v"))
	require.NoError(t, err)
	_, err = guarded.CompareAndDelete(ctx, "k", []byte("v"))
	require.NoError(t, err)
	_, err = guarded.CompareAndSwap(ctx, "k", []byte("v"), []byte("w"))
	require.NoError(t, err)

	for _, verb := range []string{"Put", "Get", "Delete", "Scan", "List", "PutIfAbsent", "CompareAndDelete", "CompareAndSwap"} {
		assert.Equal(t, tenantctx.SystemTenantID, inner.tenants[verb], verb)
	}
}

// TestSystemSecretsKVStore_PlainStoreGainsNoGuardedVerbs asserts the wrapper
// does not claim guarded writes its inner store cannot make atomically.
func TestSystemSecretsKVStore_PlainStoreGainsNoGuardedVerbs(t *testing.T) {
	store := newSystemSecretsKVStore(&tenantRecordingStore{t: t, tenants: map[string]string{}})
	_, ok := store.(secretsGuardedStore)
	assert.False(t, ok)
}
