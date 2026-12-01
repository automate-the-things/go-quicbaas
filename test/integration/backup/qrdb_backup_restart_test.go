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
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// qrdbBackupRestartNode is the compose service the test restarts; its gRPC
// endpoint is GetClusterEndpoints()[0].
const qrdbBackupRestartNode = "test-node1"

// newQRDBBackupTestClient returns a system administrator SDK client over gRPC
// to node 1 and its qrdb backup client. The client is closed at test end.
func newQRDBBackupTestClient(t *testing.T) quicbaas.QRDBBackupClient {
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
	bk, err := client.Storage().QRDBBackup()
	require.NoError(t, err)
	return bk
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

	bk := newQRDBBackupTestClient(t)
	info, err := bk.CreateBackup(ctx, &quicbaas.QRDBBackupRequest{})
	require.NoError(t, err)
	require.NotNil(t, info)
	require.NotEmpty(t, info.ID)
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
}
