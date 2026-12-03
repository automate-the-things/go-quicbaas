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

//go:build integration

package backup

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/util/id"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// qrdbBackupRestartNode is the compose service the test restarts; its gRPC
// endpoint is GetClusterEndpoints()[0].
const qrdbBackupRestartNode = "test-node1"

// newQRDBBackupTestClient returns a system administrator SDK client over gRPC
// to node 1 and its qrdb backup client. The client is closed at test end.
func newQRDBBackupTestClient(t *testing.T) quicbaas.QRDBBackupClient {
	t.Helper()
	bk, err := newQRDBBackupSDKClient(t).Storage().QRDBBackup()
	require.NoError(t, err)
	return bk
}

// newQRDBBackupSDKClient opens a system-admin SDK client to node 1. Its KV
// writes carry no shard, so the service stores them on the platform shard,
// the keyspace the durable backup covers.
func newQRDBBackupSDKClient(t *testing.T) quicbaas.Client {
	t.Helper()
	tlsCfg, err := helpers.IntegrationTLSConfig()
	require.NoError(t, err)
	client, err := quicbaas.NewClient(helpers.GetClusterEndpoints()[0],
		quicbaas.WithTLSConfig(tlsCfg),
		quicbaas.WithAuthToken(helpers.SystemAdminBearer(t)),
		quicbaas.WithTimeout(60*time.Second),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// TestQRDBBackupSurvivesNodeRestart creates a qrdb backup over the SDK's gRPC
// QRDBBackup client, restarts the node, and checks the backup is still
// listed, readable, valid and restorable: the node's durable backup storage
// serves the qrdb.v1 backup API.
func TestQRDBBackupSurvivesNodeRestart(t *testing.T) {
	requireCluster(t)
	docker := helpers.NewDockerManager()
	if !docker.IsAvailable() {
		t.Skip("restarting a node needs Docker Compose")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// A unique key on the platform shard: the backup must carry its value
	// across the restart and the restore must put it back.
	nonce := time.Now().UnixNano()
	entityType := "qrdb_backup_restart"
	entityID := id.HashString(fmt.Sprintf("qrdb-backup-restart-%d", nonce))
	original := []byte(fmt.Sprintf("before-backup-%d", nonce))
	changed := []byte(fmt.Sprintf("after-backup-%d", nonce))

	kv := newQRDBBackupSDKClient(t).KV()
	_, err := kv.Put(ctx, &service.PutRequest{
		EntityType:  entityType,
		ID:          entityID,
		Data:        original,
		Consistency: service.ConsistencyLevelLinearizable,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), time.Minute)
		defer cleanupCancel()
		if _, err := newQRDBBackupSDKClient(t).KV().Delete(cleanupCtx, &service.DeleteRequest{
			EntityType:  entityType,
			ID:          entityID,
			Consistency: service.ConsistencyLevelLinearizable,
		}); err != nil {
			t.Logf("delete key %s/%d: %v", entityType, entityID, err)
		}
	})

	bk := newQRDBBackupTestClient(t)
	info, err := bk.CreateBackup(ctx, &quicbaas.QRDBBackupRequest{})
	require.NoError(t, err)
	require.NotNil(t, info)
	require.NotEmpty(t, info.ID)

	// Change the key after the backup, so only a real restore brings back
	// the original value.
	_, err = kv.Put(ctx, &service.PutRequest{
		EntityType:  entityType,
		ID:          entityID,
		Data:        changed,
		Consistency: service.ConsistencyLevelLinearizable,
	})
	require.NoError(t, err)
	cur, err := kv.Get(ctx, &service.GetRequest{
		EntityType:  entityType,
		ID:          entityID,
		Consistency: service.ConsistencyLevelLinearizable,
	})
	require.NoError(t, err)
	require.Equal(t, changed, cur.Data, "the overwrite must be visible before the restore")
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), time.Minute)
		defer cleanupCancel()
		if err := newQRDBBackupTestClient(t).DeleteBackup(cleanupCtx, info.ID); err != nil {
			t.Logf("delete backup %s: %v", info.ID, err)
		}
	})

	require.NoError(t, docker.RestartNode(ctx, t, qrdbBackupRestartNode))

	// The old connection is gone: wait for a fresh client to list backups.
	var after quicbaas.QRDBBackupClient
	var listed []quicbaas.QRDBBackupInfo
	require.NoError(t, helpers.Poll(ctx, 2*time.Second, 180*time.Second, func(ctx context.Context) (bool, error) {
		c := newQRDBBackupTestClient(t)
		list, err := c.ListBackups(ctx)
		if err != nil {
			t.Logf("list backups after restart: %v", err)
			return false, nil
		}
		after, listed = c, list
		return true, nil
	}))

	ids := make([]string, 0, len(listed))
	for _, item := range listed {
		ids = append(ids, item.ID)
	}
	require.Contains(t, ids, info.ID, "the backup must survive the node restart")

	got, err := after.GetBackup(ctx, info.ID)
	require.NoError(t, err)
	require.Equal(t, info.Checksum, got.Checksum)

	vr, err := after.VerifyBackup(ctx, info.ID)
	require.NoError(t, err)
	require.True(t, vr.Valid, "verify errors: %v", vr.Errors)

	_, err = after.RestoreBackup(ctx, &quicbaas.QRDBRestoreRequest{BackupID: info.ID})
	require.NoError(t, err)

	// RestoreBackup returns after the restore completed: one read through a
	// fresh client must see the value written before the backup.
	restored, err := newQRDBBackupSDKClient(t).KV().Get(ctx, &service.GetRequest{
		EntityType:  entityType,
		ID:          entityID,
		Consistency: service.ConsistencyLevelLinearizable,
	})
	require.NoError(t, err)
	require.Equal(t, original, restored.Data, "the restore must recover the value written before the backup")
}
