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

//go:build !integration

package service

import (
	"context"
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// writeErrorKVStore reads normally and fails every write.
type writeErrorKVStore struct {
	*mockKVStoreForKMS
}

func (s *writeErrorKVStore) Put(_ context.Context, _ string, _ []byte) error {
	return stderrors.New("raft: no leader")
}

// defaultKeyManager returns a key manager that holds the keys keyIDs.
func defaultKeyManager(keyIDs ...string) *mockKMSManager {
	mgr := newMockKMSManager()
	for _, id := range keyIDs {
		mgr.keys[id] = &mockKeyData{keyID: id, algorithm: "AES-256-GCM", version: 1, status: "enabled", createdAt: time.Now()}
	}
	return mgr
}

// A default key set before a restart is still the default after it: the
// second service shares only the key manager and the store with the first.
func TestKMSService_SetDefaultKey_SurvivesRestart(t *testing.T) {
	ctx := systemTenantCtx()
	mgr := defaultKeyManager("key-a", "key-b")
	store := &mockKVStoreForKMS{data: make(map[string][]byte)}

	before := newKMSService(mgr, newMockLogger())
	before.SetKVStore(store)
	resp, err := before.SetDefaultKey(ctx, &SetDefaultKeyRequest{Name: "key-a"})
	require.NoError(t, err)
	assert.True(t, resp.IsDefault)
	assert.Empty(t, resp.PreviousDefault)

	after := newKMSService(mgr, newMockLogger())
	after.SetKVStore(store)
	resp, err = after.SetDefaultKey(ctx, &SetDefaultKeyRequest{Name: "key-b"})
	require.NoError(t, err)
	assert.Equal(t, "key-b", resp.Name)
	assert.Equal(t, "key-a", resp.PreviousDefault)
}

// Two tenants that own a key of the same name keep separate defaults.
func TestKMSService_SetDefaultKey_IsPerTenant(t *testing.T) {
	const name = "shared-name"
	tenants := []string{scopeOwnerTenant, scopeOtherTenant}
	store := &mockKVStoreForKMS{data: make(map[string][]byte)}
	svc := newKMSService(defaultKeyManager(
		tenantScopedKeyID(scopeOwnerTenant, name),
		tenantScopedKeyID(scopeOtherTenant, name),
	), newMockLogger())
	svc.SetKVStore(store)

	for _, tenant := range tenants {
		ctx := tenantctx.WithTenant(context.Background(), tenant)
		resp, err := svc.SetDefaultKey(ctx, &SetDefaultKeyRequest{Name: name})
		require.NoError(t, err)
		assert.Empty(t, resp.PreviousDefault, "tenant %s must not see another tenant's default", tenant)
	}

	require.Len(t, store.data, len(tenants))
	for _, tenant := range tenants {
		assert.Equal(t, name, string(store.data[kmsDefaultKeyKey(tenant)]))
	}
}

func TestKMSService_SetDefaultKey_Errors(t *testing.T) {
	const name = "key-a"
	newStore := func() *mockKVStoreForKMS {
		return &mockKVStoreForKMS{data: make(map[string][]byte)}
	}
	unreadable := &readErrorKVStore{mockKVStoreForKMS: newStore()}
	timedOut := defaultKeyManager(name)
	timedOut.getKeyFn = func(context.Context, string) (interface{}, error) {
		return nil, &errors.QBError{Code: errors.ErrTimeout, Err: stderrors.New("lookup timed out")}
	}

	tests := []struct {
		name  string
		mgr   *mockKMSManager
		store interfaces.KVStore
		want  errors.ErrorCode
	}{
		{name: "missing key", mgr: defaultKeyManager(), store: newStore(), want: errors.ErrNotFound},
		{name: "failed lookup", mgr: timedOut, store: newStore(), want: errors.ErrTimeout},
		{name: "no store", mgr: defaultKeyManager(name), want: errors.ErrUnavailable},
		{name: "store read fails", mgr: defaultKeyManager(name), store: unreadable, want: errors.ErrStorage},
		{name: "store write fails", mgr: defaultKeyManager(name), store: &writeErrorKVStore{mockKVStoreForKMS: newStore()}, want: errors.ErrStorage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := newKMSService(tt.mgr, newMockLogger())
			if tt.store != nil {
				svc.SetKVStore(tt.store)
			}

			resp, err := svc.SetDefaultKey(systemTenantCtx(), &SetDefaultKeyRequest{Name: name})
			require.Nil(t, resp)
			var qbErr *errors.QBError
			require.ErrorAs(t, err, &qbErr)
			assert.Equal(t, tt.want, qbErr.Code)
		})
	}
	assert.Zero(t, unreadable.puts.Load(), "no default may be written after a failed read")
}
