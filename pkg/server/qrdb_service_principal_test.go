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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestQRDBServiceContext_RefusedWithoutANode pins that the server's own
// storage never falls back to the caller's context: with no hosted node there
// is no principal, and the bind refuses.
func TestQRDBServiceContext_RefusedWithoutANode(t *testing.T) {
	srv := withTempServer(t)
	require.Nil(t, srv.getQRDBNode())

	ctx, err := srv.qrdbServiceContext(context.Background())
	require.ErrorIs(t, err, qrdbnode.ErrNoServicePrincipal)
	assert.Nil(t, ctx)
}

// TestSDKKVStore_EmbeddedCallsRunAsTheServicePrincipal pins both halves of
// the binding on a real node built as production builds it: a bare context
// through a store bound to Node.ServiceContext is served, and the same client
// with no binding is refused by go-qrdb as unauthenticated.
func TestSDKKVStore_EmbeddedCallsRunAsTheServicePrincipal(t *testing.T) {
	ctx := context.Background()
	cfg := &qrdbsdk.DaemonConfig{}
	cfg.Raft.DataDir = t.TempDir()
	cfg.Databases = []qrdbsdk.DaemonDatabaseConfig{{Name: "default", Backend: "memory"}}
	node, err := qrdbnode.NewStandaloneNode(ctx, cfg, nil, qrdbServicePrincipalOption())
	require.NoError(t, err)
	t.Cleanup(func() { _ = node.Close() })

	bound := newSDKKVStore(node.Client(), 1, node.ServiceContext)
	require.NoError(t, bound.Put(ctx, "principal/key", []byte("v")))
	got, err := bound.Get(ctx, "principal/key")
	require.NoError(t, err)
	assert.Equal(t, []byte("v"), got)

	unbound := newSDKKVStore(node.Client(), 1, nil)
	_, err = unbound.Get(ctx, "principal/key")
	require.ErrorIs(t, err, qrdbsdk.ErrUnauthenticated)
}

// TestSDKKVStore_BindErrorSendsNothing pins that a refused bind fails the
// call before it reaches the client: nothing is written.
func TestSDKKVStore_BindErrorSendsNothing(t *testing.T) {
	ctx := context.Background()
	cfg := &qrdbsdk.DaemonConfig{}
	cfg.Raft.DataDir = t.TempDir()
	cfg.Databases = []qrdbsdk.DaemonDatabaseConfig{{Name: "default", Backend: "memory"}}
	node, err := qrdbnode.NewStandaloneNode(ctx, cfg, nil, qrdbServicePrincipalOption())
	require.NoError(t, err)
	t.Cleanup(func() { _ = node.Close() })

	refuse := func(context.Context) (context.Context, error) { return nil, qrdbnode.ErrNoServicePrincipal }
	refused := newSDKKVStore(node.Client(), 1, refuse)
	require.ErrorIs(t, refused.Put(ctx, "refused/key", []byte("v")), qrdbnode.ErrNoServicePrincipal)

	bound := newSDKKVStore(node.Client(), 1, node.ServiceContext)
	exists, err := bound.Exists(ctx, "refused/key")
	require.NoError(t, err)
	assert.False(t, exists, "a refused bind must write nothing")
}
