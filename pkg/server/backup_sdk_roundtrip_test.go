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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/backup"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
	backupclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/backup"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	sdkembedded "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/embedded"
)

// newBackupSDKClient returns a Go SDK backup client that reaches the server's
// own backup manager through the SDK embedded transport and the pkg/service
// backup service, wired the way startService wires them. The server's backup
// manager must already be running.
//
// The facade's Close is not called: it would close the backup manager, which
// the server owns and stops through stopBackupManager.
func newBackupSDKClient(t *testing.T, srv *Server) backupclient.Client {
	t.Helper()
	require.NotNil(t, srv.backupManager, "the server's backup manager must be started first")

	svc, err := service.NewServiceBuilder().
		WithLogger(logger.NewAdapter(srv.logger)).
		WithConfig(&service.ServiceConfig{
			NodeID:  1,
			Version: "test",
			Shards:  []uint64{qbshards.PlatformShardID},
		}).
		WithQRDBClient(srv.qrdbClient).
		WithBackupManager(service.NewBackupManagerAdapter(srv.backupManager)).
		Build()
	require.NoError(t, err, "the backup service facade must build")

	tr, err := sdkembedded.New(svc)
	require.NoError(t, err, "the SDK embedded transport must build")

	client := backupclient.NewClient(tr)
	require.NotNil(t, client)
	return client
}

// TestServerBackup_SDKClientRoundTripRestoresLiveKey backs up a stored key
// through the Go SDK backup client, changes it, restores the backup through
// the same client and reads the old value back.
func TestServerBackup_SDKClientRoundTripRestoresLiveKey(t *testing.T) {
	srv := newBackupTestServer(t)
	startBackupTestNode(t, srv)
	require.NoError(t, srv.startBackupManager())
	t.Cleanup(func() { _ = srv.stopBackupManager() })
	client := newBackupSDKClient(t, srv)

	ctx := context.Background()
	kv := srv.GetKVStore(qbshards.PlatformShardID)
	require.NoError(t, kv.Put(ctx, "backup-test/sdk-k1", []byte("v1")))

	created, err := client.Create(ctx, &backupclient.BackupRequest{})
	require.NoError(t, err)
	require.NotNil(t, created)
	require.NotEmpty(t, created.BackupID)
	assert.Equal(t, "completed", created.Status)
	assert.False(t, created.CreatedAt.IsZero(), "CreatedAt must be set")
	id := created.BackupID

	listed, err := client.List(ctx)
	require.NoError(t, err)
	require.NotNil(t, listed)
	ids := make([]string, 0, len(listed.Backups))
	for _, b := range listed.Backups {
		ids = append(ids, b.ID)
	}
	assert.Contains(t, ids, id)

	require.NoError(t, kv.Put(ctx, "backup-test/sdk-k1", []byte("v2")))
	require.NoError(t, kv.Put(ctx, "backup-test/sdk-k2", []byte("later")))

	restored, err := client.Restore(ctx, &backupclient.RestoreRequest{BackupID: id})
	require.NoError(t, err)
	require.NotNil(t, restored)
	assert.True(t, restored.Restored)
	assert.Equal(t, "completed", restored.Status)
	assert.Equal(t, "restore-"+id, restored.JobID)

	got, err := kv.Get(ctx, "backup-test/sdk-k1")
	require.NoError(t, err)
	assert.Equal(t, "v1", string(got))

	// Keys created after the backup stay in place.
	got, err = kv.Get(ctx, "backup-test/sdk-k2")
	require.NoError(t, err)
	assert.Equal(t, "later", string(got))
}

// TestServerBackup_SDKClientCreateRefusesZeroShardBackup pins the refusal of
// a backup when the raft node reports no shards: the Go SDK caller gets an
// error it can identify as *backup.NoShardsError, and nothing is uploaded.
// Whether a raft node that reports no shards should instead fall back to a
// whole-store snapshot is an open decision outside this test.
func TestServerBackup_SDKClientCreateRefusesZeroShardBackup(t *testing.T) {
	srv := newBackupTestServer(t)
	startBackupTestNode(t, srv)
	srv.raftNode = newStandaloneRaftNode(1, "127.0.0.1:0")
	require.NoError(t, srv.startBackupManager())
	t.Cleanup(func() { _ = srv.stopBackupManager() })
	client := newBackupSDKClient(t, srv)

	ctx := context.Background()
	kv := srv.GetKVStore(qbshards.PlatformShardID)
	require.NoError(t, kv.Put(ctx, "backup-test/sdk-zero", []byte("v1")))

	resp, err := client.Create(ctx, &backupclient.BackupRequest{})
	require.Error(t, err)
	assert.Nil(t, resp)

	var noShards *backup.NoShardsError
	require.True(t, errors.As(err, &noShards), "SDK error must carry *backup.NoShardsError, got %v", err)
	assert.Equal(t, "backup.CreateBackup", noShards.Op)
	assert.Equal(t, sdkerrors.CodeInternal, sdkerrors.Code(err))
	assert.True(t, strings.Contains(err.Error(), "no shards"), "error text: %q", err.Error())

	listed, err := client.List(ctx)
	require.NoError(t, err)
	require.NotNil(t, listed)
	assert.Empty(t, listed.Backups, "a refused backup must upload nothing")
}
