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

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
)

var backupStatusEpoch = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

// backupsByID lists backups the way the server does: in the order given
// (the order of their IDs), at most the requested number of them. A positive
// serverMax is the largest page the server answers.
func backupsByID(all []cli.BackupInfo, serverMax int) func(context.Context, *BackupListRequest) (*cli.BackupListResponse, error) {
	return func(_ context.Context, req *BackupListRequest) (*cli.BackupListResponse, error) {
		n := len(all)
		if req.Limit > 0 && req.Limit < n {
			n = req.Limit
		}
		if serverMax > 0 && serverMax < n {
			n = serverMax
		}
		return &cli.BackupListResponse{Backups: all[:n], TotalCount: len(all)}, nil
	}
}

// runActiveBackupStatus runs `backup status` with no backup ID against list
// and returns the status it prints.
func runActiveBackupStatus(t *testing.T, list func(context.Context, *BackupListRequest) (*cli.BackupListResponse, error)) cli.BackupStatusResponse {
	t.Helper()
	oldFactory, oldTimeout, oldFormat := backupClientFactory, globalTimeout, backupOutputFormat
	t.Cleanup(func() {
		backupClientFactory, globalTimeout, backupOutputFormat = oldFactory, oldTimeout, oldFormat
	})
	backupClientFactory = func() (BackupClient, error) {
		return &mockBackupClientForStatus{ListBackupsFunc: list}, nil
	}
	globalTimeout = 30 * time.Second
	backupOutputFormat = "json"

	var err error
	out := captureStdoutOutput(func() {
		err = runBackupStatusCommand(&cobra.Command{}, nil)
	})
	require.NoError(t, err)

	var got cli.BackupStatusResponse
	require.NoError(t, json.Unmarshal([]byte(out), &got), "output: %s", out)
	return got
}

// numberedBackups returns n backups in ID order, each older than the one
// before it, except the last, which is the newest.
func numberedBackups(n int) []cli.BackupInfo {
	all := make([]cli.BackupInfo, 0, n)
	for i := range n {
		all = append(all, cli.BackupInfo{
			ID:        fmt.Sprintf("backup-%05d", i),
			Timestamp: backupStatusEpoch.Add(-time.Duration(i) * time.Hour),
		})
	}
	all[n-1].Timestamp = backupStatusEpoch.Add(time.Hour)
	return all
}

func TestBackupStatus_ShowsTheNewestBackup(t *testing.T) {
	got := runActiveBackupStatus(t, backupsByID([]cli.BackupInfo{
		{ID: "backup-a", Type: "full", Size: 1, Timestamp: backupStatusEpoch.Add(time.Hour)},
		{ID: "backup-b", Type: "full", Size: 2, NumShards: 3, Timestamp: backupStatusEpoch.Add(2 * time.Hour)},
		{ID: "backup-c", Type: "full", Size: 3, Timestamp: backupStatusEpoch},
	}, 0))

	assert.Equal(t, "backup-b", got.BackupID)
	assert.Equal(t, int64(2), got.BytesTotal)
	assert.Equal(t, 3, got.ShardsTotal)
	assert.True(t, got.Timestamp.Equal(backupStatusEpoch.Add(2*time.Hour)), "timestamp %v", got.Timestamp)
	assert.Equal(t, "Last backup: backup-b (full)", got.Message)
}

// The newest backup can have the last ID, past the first page.
func TestBackupStatus_ReadsPastTheFirstPage(t *testing.T) {
	for _, n := range []int{backupStatusPageSize, backupStatusPageSize + 1, backupStatusPageSize*10 + 1} {
		all := numberedBackups(n)
		got := runActiveBackupStatus(t, backupsByID(all, 0))
		assert.Equal(t, all[n-1].ID, got.BackupID, "%d backups", n)
		assert.NotContains(t, got.Message, "newest of", "%d backups", n)
	}
}

// A transport without a total reports the length of the page as the total.
func TestBackupStatus_ReadsPastAFullPageWithoutATotal(t *testing.T) {
	all := numberedBackups(backupStatusPageSize + 1)
	list := backupsByID(all, 0)
	got := runActiveBackupStatus(t, func(ctx context.Context, req *BackupListRequest) (*cli.BackupListResponse, error) {
		resp, err := list(ctx, req)
		if err == nil {
			resp.TotalCount = len(resp.Backups)
		}
		return resp, err
	})
	assert.Equal(t, all[len(all)-1].ID, got.BackupID)
}

// When the server answers fewer backups than it says it has, the message
// says how many were looked at.
func TestBackupStatus_SaysWhenBackupsWereNotListed(t *testing.T) {
	got := runActiveBackupStatus(t, backupsByID(numberedBackups(5), 2))
	assert.Equal(t, "backup-00000", got.BackupID)
	assert.Contains(t, got.Message, "newest of the 2 backups listed, out of 5")
}
