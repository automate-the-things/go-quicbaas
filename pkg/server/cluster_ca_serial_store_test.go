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

package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestClusterCASerialStore_IsTheOneEmbeddedNode proves the cluster CA's
// used serial numbers live in the embedded qrdb node's control-plane
// keyspace, not in a node-local file store: a serial issued through one
// node's generator is in the node's KV and collides on any other generator
// over the same store.
func TestClusterCASerialStore_IsTheOneEmbeddedNode(t *testing.T) {
	srv := newBackupTestServer(t)
	startBackupTestNode(t, srv)
	// The test reads the shard as the platform task under test: the serial
	// store's own calls bind the service principal themselves.
	ctx, err := nodeServiceContext(srv.getQRDBNode())(context.Background())
	require.NoError(t, err)

	store, err := srv.clusterCASerialStore()
	require.NoError(t, err)
	issued, err := xkmssdk.NewSerialGenerator(xkmssdk.NewBackendStorage(store)).Generate(ctx)
	require.NoError(t, err)

	shard, err := srv.qrdbClient.ForShard(clusterCAShardID)
	require.NoError(t, err)
	keys, err := shard.KV().Scan(ctx, clusterCASerialsPrefix)
	require.NoError(t, err)
	require.NotEmpty(t, keys, "the issued serial must be in the node's keyspace")
	for k := range keys {
		assert.True(t, strings.HasPrefix(k, clusterCASerialsPrefix), "serial key %q", k)
	}

	other, err := srv.clusterCASerialStore()
	require.NoError(t, err)
	err = xkmssdk.NewSerialGenerator(xkmssdk.NewBackendStorage(other)).MarkUsed(ctx, issued)
	assert.Error(t, err, "a serial another generator issued must collide")

	_, statErr := os.Stat(filepath.Join(srv.clusterCACacheDir(), "ca-serials"))
	assert.True(t, os.IsNotExist(statErr), "no node-local serial store")
}
