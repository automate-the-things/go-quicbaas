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
	"errors"
	"testing"

	"github.com/jeremyhahn/go-qrdb/pkg/keywrap"
	"github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fixedStoreResolver resolves every tenant to one store, or fails.
type fixedStoreResolver struct {
	store kvstore.KVStore
	err   error
}

func (r fixedStoreResolver) Resolve(context.Context, string) (kvstore.KVStore, error) {
	return r.store, r.err
}

func TestSealedKeyWrap_WrapsAndUnwrapsUnderAStoredKEK(t *testing.T) {
	store := qrdbsdk.NewMemoryKVStore()
	p := &sealedKeyWrapProvider{system: fixedStoreResolver{store: store}}
	ctx := context.Background()

	wrapped, err := p.Wrap(ctx, "acme", []byte("tenant data key"))
	require.NoError(t, err)
	exists, err := store.Exists(ctx, sealedKEKPrefix+"acme")
	require.NoError(t, err)
	assert.True(t, exists, "the key-encrypting key is a record in the sealed store, not a file")

	plain, err := p.Unwrap(ctx, "acme", wrapped)
	require.NoError(t, err)
	assert.Equal(t, []byte("tenant data key"), plain)

	again, err := p.Wrap(ctx, "acme", []byte("second key"))
	require.NoError(t, err)
	plain, err = p.Unwrap(ctx, "acme", again)
	require.NoError(t, err)
	assert.Equal(t, []byte("second key"), plain, "the stored key-encrypting key is reused")
}

func TestSealedKeyWrap_RefusesTheWrongKeyRefAndTamperedBytes(t *testing.T) {
	p := &sealedKeyWrapProvider{system: fixedStoreResolver{store: qrdbsdk.NewMemoryKVStore()}}
	ctx := context.Background()
	wrapped, err := p.Wrap(ctx, "acme", []byte("tenant data key"))
	require.NoError(t, err)
	_, err = p.Wrap(ctx, "other", []byte("x"))
	require.NoError(t, err)

	var unwrapFailed *keywrap.UnwrapFailedError
	_, err = p.Unwrap(ctx, "other", wrapped)
	assert.ErrorAs(t, err, &unwrapFailed, "another key reference's key-encrypting key does not unwrap")

	tampered := append([]byte(nil), wrapped...)
	tampered[len(tampered)-1] ^= 0x01
	_, err = p.Unwrap(ctx, "acme", tampered)
	assert.ErrorAs(t, err, &unwrapFailed)

	_, err = p.Unwrap(ctx, "never-wrapped", wrapped)
	assert.ErrorAs(t, err, &unwrapFailed, "a key reference with no key-encrypting key does not unwrap")
}

func TestSealedKeyWrap_UnusableWhileTheStoreIsUnavailable(t *testing.T) {
	sealed := errors.New("barrier sealed")
	p := &sealedKeyWrapProvider{system: fixedStoreResolver{err: sealed}}

	_, err := p.Wrap(context.Background(), "acme", []byte("k"))
	assert.ErrorIs(t, err, sealed)
	_, err = p.Unwrap(context.Background(), "acme", []byte("k"))
	assert.ErrorIs(t, err, sealed)
}

func TestNodeStoreResolver_RefusesWithoutANode(t *testing.T) {
	_, err := nodeStoreResolver{server: &Server{}}.Resolve(context.Background(), "acme")
	assert.ErrorIs(t, err, errNodeStoreResolverUnavailable)
}
