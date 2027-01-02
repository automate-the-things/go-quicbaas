//go:build !integration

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
	"encoding/json"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errDeliveryStore = errors.New("injected delivery record store failure")

// faultyDeliveryStore fails or loses operations on the delivery record only;
// the first-boot claim goes through.
type faultyDeliveryStore struct {
	firstBootClaimStore
	getErr   error
	writeErr error
	lose     bool
}

func (s *faultyDeliveryStore) Get(ctx context.Context, key string) ([]byte, error) {
	if key == firstBootDeliveryKey && s.getErr != nil {
		return nil, s.getErr
	}
	return s.firstBootClaimStore.Get(ctx, key)
}

func (s *faultyDeliveryStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if key == firstBootDeliveryKey && (s.writeErr != nil || s.lose) {
		return false, s.writeErr
	}
	return s.firstBootClaimStore.PutIfAbsent(ctx, key, value)
}

func (s *faultyDeliveryStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if key == firstBootDeliveryKey && (s.writeErr != nil || s.lose) {
		return false, s.writeErr
	}
	return s.firstBootClaimStore.CompareAndSwap(ctx, key, expected, next)
}

func newDeliveryStore(t *testing.T) firstBootClaimStore {
	t.Helper()
	var kv any = qrdbsdk.NewMemoryKVStore()
	store, ok := kv.(firstBootClaimStore)
	require.True(t, ok)
	return store
}

// TestFirstBootDeliveryRecord pins the record of the delivered first-boot
// credential: written once, replaced by guarded writes only, and never read as
// a delivery when it is missing, foreign or unreadable.
func TestFirstBootDeliveryRecord(t *testing.T) {
	ctx := context.Background()
	requireRecordError := func(t *testing.T, err, cause error) {
		t.Helper()
		require.ErrorAs(t, err, new(*FirstBootDeliveryRecordError))
		require.ErrorIs(t, err, cause)
	}
	requireDelivered := func(t *testing.T, store firstBootClaimStore, userID uint64, thumbprint string, want bool) {
		t.Helper()
		got, err := firstBootCredentialDelivered(ctx, store, userID, thumbprint)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}

	t.Run("write, repeat and replace", func(t *testing.T) {
		store := newDeliveryStore(t)
		requireDelivered(t, store, 7, "first", false)
		require.NoError(t, recordFirstBootDelivery(ctx, store, 7, "first"))
		requireDelivered(t, store, 7, "first", true)
		requireDelivered(t, store, 8, "first", false)
		requireDelivered(t, store, 7, "second", false)
		requireDelivered(t, store, 7, "", false)

		value, err := store.Get(ctx, firstBootDeliveryKey)
		require.NoError(t, err)
		var fields map[string]any
		require.NoError(t, json.Unmarshal(value, &fields))
		assert.Len(t, fields, 2, "the record names the user and the thumbprint only")

		// The same record again writes nothing: a store that refuses writes
		// does not fail it.
		require.NoError(t, recordFirstBootDelivery(ctx, &faultyDeliveryStore{firstBootClaimStore: store, writeErr: errDeliveryStore}, 7, "first"))

		require.NoError(t, recordFirstBootDelivery(ctx, store, 7, "second"))
		requireDelivered(t, store, 7, "first", false)
		requireDelivered(t, store, 7, "second", true)
	})

	t.Run("a lost or failed write", func(t *testing.T) {
		for _, existing := range []bool{false, true} {
			store := newDeliveryStore(t)
			if existing {
				require.NoError(t, recordFirstBootDelivery(ctx, store, 7, "first"))
			}
			requireRecordError(t, recordFirstBootDelivery(ctx, &faultyDeliveryStore{firstBootClaimStore: store, lose: true}, 7, "second"), errFirstBootDeliveryWriteLost)
			requireRecordError(t, recordFirstBootDelivery(ctx, &faultyDeliveryStore{firstBootClaimStore: store, writeErr: errDeliveryStore}, 7, "second"), errDeliveryStore)
			requireDelivered(t, store, 7, "second", false)
			requireDelivered(t, store, 7, "first", existing)
		}
	})

	t.Run("a failed read", func(t *testing.T) {
		store := &faultyDeliveryStore{firstBootClaimStore: newDeliveryStore(t), getErr: errDeliveryStore}
		requireRecordError(t, recordFirstBootDelivery(ctx, store, 7, "first"), errDeliveryStore)
		delivered, err := firstBootCredentialDelivered(ctx, store, 7, "first")
		requireRecordError(t, err, errDeliveryStore)
		assert.False(t, delivered)
	})

	t.Run("no store and no thumbprint", func(t *testing.T) {
		requireRecordError(t, recordFirstBootDelivery(ctx, nil, 7, "first"), ErrTenantStoreNotAtomic)
		_, err := firstBootCredentialDelivered(ctx, nil, 7, "first")
		requireRecordError(t, err, ErrTenantStoreNotAtomic)
		requireRecordError(t, recordFirstBootDelivery(ctx, newDeliveryStore(t), 7, ""), errFirstBootDeliveryNoThumbprint)
	})

	t.Run("an undecodable value", func(t *testing.T) {
		store := newDeliveryStore(t)
		_, err := store.PutIfAbsent(ctx, firstBootDeliveryKey, []byte("not json"))
		require.NoError(t, err)
		delivered, err := firstBootCredentialDelivered(ctx, store, 7, "first")
		require.ErrorAs(t, err, new(*FirstBootDeliveryRecordError))
		assert.False(t, delivered)
		require.NoError(t, recordFirstBootDelivery(ctx, store, 7, "first"), "a new delivery replaces it")
		requireDelivered(t, store, 7, "first", true)
	})
}
