//go:build !integration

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

// node_shard_client_test.go drives the per-shard SDK client of a Server whose
// embedded qrdb node was started by initStandaloneQRDBNode.

package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// startNodeShardClient starts srv's embedded node and wires the node-backed
// ShardedClient to it. The node is stopped when the test ends, if the test did
// not stop it.
func startNodeShardClient(t *testing.T, srv *Server) {
	t.Helper()
	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init must succeed")
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	srv.qrdbClient = newNodeBackedShardedClient(srv.qrdbNode)
}

// TestServer_NodeShardClient_WritesAndReads proves ForShard on a started node
// returns the node's own client, the same one for a repeated shard, and that a
// value written through it reads back.
func TestServer_NodeShardClient_WritesAndReads(t *testing.T) {
	srv := withTempServer(t)
	startNodeShardClient(t, srv)
	ctx := context.Background()

	client, err := srv.qrdbClient.ForShard(1)
	require.NoError(t, err)
	require.Same(t, srv.qrdbNode.Client(), client, "ForShard must return the node's client")

	const key = "node-shard-client/round-trip"
	require.NoError(t, client.KV().Put(ctx, key, []byte("value")))

	again, err := srv.qrdbClient.ForShard(1)
	require.NoError(t, err)
	require.Same(t, client, again, "a repeated shard must return the same client")

	got, err := again.KV().Get(ctx, key)
	require.NoError(t, err)
	assert.Equal(t, []byte("value"), got)
}

// TestServer_NodeShardClient_ValueSurvivesRestart proves a value written
// through the shard client is still there when a second Server starts its node
// on the data directory the first one shut down on.
func TestServer_NodeShardClient_ValueSurvivesRestart(t *testing.T) {
	first := withTempServer(t)
	// The memory engine keeps nothing across a stop.
	first.config.Storage.Backend = config.StorageBackendPebble
	startNodeShardClient(t, first)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	client, err := first.qrdbClient.ForShard(1)
	require.NoError(t, err)
	const key = "node-shard-client/restart"
	require.NoError(t, client.KV().Put(ctx, key, []byte("kept")))

	require.NoError(t, first.Shutdown(ctx))
	require.Nil(t, first.getQRDBNode(), "Shutdown must stop the node")

	second, err := NewServer(first.config)
	require.NoError(t, err)
	startNodeShardClient(t, second)

	client, err = second.qrdbClient.ForShard(1)
	require.NoError(t, err)
	got, err := client.KV().Get(ctx, key)
	require.NoError(t, err, "the value must survive the restart")
	assert.Equal(t, []byte("kept"), got)
}

// TestServer_NodeShardClient_ServiceRoundTrip proves the facade startService
// builds on a started node stores, returns and deletes an entity, and that
// Shutdown stops the node it ran on.
func TestServer_NodeShardClient_ServiceRoundTrip(t *testing.T) {
	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init must succeed")
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	require.NoError(t, srv.startService())
	// Entities are tenant-scoped; first boot creates the system tenant.
	ctx, cancel := context.WithTimeout(tenantctx.WithSystem(context.Background()), time.Minute)
	defer cancel()

	const entity = "node_shard_client"
	_, err := srv.quicBaaSService.Put(ctx, &service.PutRequest{EntityType: entity, ID: 1, Data: []byte("value")})
	require.NoError(t, err)

	got, err := srv.quicBaaSService.Get(ctx, &service.GetRequest{EntityType: entity, ID: 1})
	require.NoError(t, err)
	require.True(t, got.Found)
	assert.Equal(t, []byte("value"), got.Data)

	deleted, err := srv.quicBaaSService.Delete(ctx, &service.DeleteRequest{EntityType: entity, ID: 1})
	require.NoError(t, err)
	assert.True(t, deleted.Deleted)

	_, err = srv.quicBaaSService.Get(ctx, &service.GetRequest{EntityType: entity, ID: 1})
	require.True(t, dberrors.IsNotFound(err), "a deleted entity must not read back: %v", err)

	require.NoError(t, srv.Shutdown(ctx))
	assert.Nil(t, srv.getQRDBNode(), "Shutdown must stop the node")
}
