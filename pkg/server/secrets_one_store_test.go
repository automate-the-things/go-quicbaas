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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
)

// withSecretsTestNode gives srv a data directory and a running embedded qrdb
// node, the one store the secrets manager runs on.
func withSecretsTestNode(t *testing.T, srv *Server) *Server {
	t.Helper()
	if srv.config.Storage.DataDir == "" {
		srv.config.Storage.DataDir = t.TempDir()
	}
	startBackupTestNode(t, srv)
	return srv
}

// withSealedSecretsTestNode starts a really sealed node, as startService
// leaves it when it calls startSecrets.
func withSealedSecretsTestNode(t *testing.T) *Server {
	t.Helper()
	srv := newSealedStandaloneServer(t)
	srv.qrdbClient = newNodeBackedShardedClient(srv.qrdbNode)
	return srv
}

// TestStartSecrets_NoNodeBuildsNoSecondStore proves startSecrets never
// builds a store beside the embedded node: without the node's client it
// refuses and leaves no secrets manager.
func TestStartSecrets_NoNodeBuildsNoSecondStore(t *testing.T) {
	srv := withTempServer(t)
	srv.qrdbClient = nil

	err := srv.startSecrets()
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrSecretsNeedNode), "got %v", err)
	assert.Nil(t, srv.secretsManager, "no secrets manager over a second store")
}

// TestStartSecrets_SecretsAreTheOneEmbeddedNode proves a secret stored
// through the secrets manager is in the embedded node's platform shard.
func TestStartSecrets_SecretsAreTheOneEmbeddedNode(t *testing.T) {
	srv := withSealedSecretsTestNode(t)
	require.NoError(t, srv.startSecrets())
	require.NotNil(t, srv.secretsManager)

	ctx := context.Background()
	shard, err := srv.qrdbClient.ForShard(qbshards.PlatformShardID)
	require.NoError(t, err)
	before, err := shard.KV().Scan(ctx, "")
	require.NoError(t, err)

	require.NoError(t, srv.secretsManager.Store(auth.NewSystemContext(ctx), "row1652/one-store",
		map[string][]byte{"v": []byte("s3cret")}, nil))

	after, err := shard.KV().Scan(ctx, "")
	require.NoError(t, err)
	assert.Greater(t, len(after), len(before), "the secret must land in the node's platform shard")
}
