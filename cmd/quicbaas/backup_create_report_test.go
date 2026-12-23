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

package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
)

// withBackupCreateGlobals saves the globals backup create reads and restores
// them when the test ends.
func withBackupCreateGlobals(t *testing.T) {
	t.Helper()
	origFactory := backupClientFactory
	origCompression, origEncryption := backupCompression, backupEncryption
	origKey, origIncremental := backupEncryptKey, backupIncremental
	origPath, origFormat, origStorageType := backupStoragePath, backupOutputFormat, backupStorageType
	t.Cleanup(func() {
		backupClientFactory = origFactory
		backupCompression, backupEncryption = origCompression, origEncryption
		backupEncryptKey, backupIncremental = origKey, origIncremental
		backupStoragePath, backupOutputFormat, backupStorageType = origPath, origFormat, origStorageType
	})
	backupStorageType = "local"
	backupStoragePath = t.TempDir()
}

// answeringBackupClient installs a backup client whose create answers with
// answer and records the request it received in *got.
func answeringBackupClient(answer *cli.BackupCreateResponse, got **BackupCreateRequest) {
	backupClientFactory = func() (BackupClient, error) {
		return &MockBackupClient{
			CreateBackupFunc: func(_ context.Context, req *BackupCreateRequest) (*cli.BackupCreateResponse, error) {
				*got = req
				return answer, nil
			},
		}, nil
	}
}

// decodeCreateAnswer reads the JSON answer that follows the progress lines.
func decodeCreateAnswer(t *testing.T, out string) cli.BackupCreateResponse {
	t.Helper()
	i := strings.Index(out, "{")
	require.GreaterOrEqual(t, i, 0, "no JSON answer in output: %q", out)
	var resp cli.BackupCreateResponse
	require.NoError(t, json.Unmarshal([]byte(out[i:]), &resp), "output: %q", out)
	return resp
}

func TestBackupCreate_UnsetFlagsSendNoSetting(t *testing.T) {
	withBackupCreateGlobals(t)
	var got *BackupCreateRequest
	answeringBackupClient(&cli.BackupCreateResponse{BackupID: "bk-1", Success: true, Timestamp: time.Now()}, &got)

	cmd := newBackupCreateCommand()
	backupOutputFormat = "json"
	var err error
	out := captureStdoutOutput(func() { err = runBackupCreateCommand(cmd, []string{"nightly"}) })
	require.NoError(t, err)

	require.NotNil(t, got)
	assert.Empty(t, got.Compression, "an unset --compression sends no compression")
	assert.Empty(t, got.Encryption, "an unset --encryption sends no encryption")
	assert.Contains(t, out, "Compression: node default")
	assert.Contains(t, out, "Encryption: node default")
}

func TestBackupCreate_PrintsWhatTheNodeReported(t *testing.T) {
	withBackupCreateGlobals(t)
	var got *BackupCreateRequest
	answeringBackupClient(&cli.BackupCreateResponse{
		BackupID: "bk-2", Type: "full", Compression: "gzip", Encryption: "aes256",
		Success: true, Timestamp: time.Now(),
	}, &got)

	cmd := newBackupCreateCommand()
	require.NoError(t, cmd.Flags().Set("compression", "zstd"))
	require.NoError(t, cmd.Flags().Set("encryption", "none"))
	backupOutputFormat = "json"
	var err error
	out := captureStdoutOutput(func() { err = runBackupCreateCommand(cmd, []string{"nightly"}) })
	require.NoError(t, err)

	require.NotNil(t, got)
	assert.Equal(t, "zstd", got.Compression)
	assert.Equal(t, "none", got.Encryption)
	answer := decodeCreateAnswer(t, out)
	assert.Equal(t, "gzip", answer.Compression, "the node's compression is printed, not the requested one")
	assert.Equal(t, "aes256", answer.Encryption, "the node's encryption is printed, not the requested one")
}

func TestBackupCreate_UnreportedEncryptionIsSaid(t *testing.T) {
	withBackupCreateGlobals(t)
	var got *BackupCreateRequest
	answeringBackupClient(&cli.BackupCreateResponse{
		BackupID: "bk-3", Compression: "gzip", Success: true, Timestamp: time.Now(),
	}, &got)

	cmd := newBackupCreateCommand()
	require.NoError(t, cmd.Flags().Set("encryption", "aes256"))
	backupOutputFormat = "json"
	var err error
	out := captureStdoutOutput(func() { err = runBackupCreateCommand(cmd, []string{"nightly"}) })
	require.NoError(t, err)

	answer := decodeCreateAnswer(t, out)
	assert.Equal(t, "gzip", answer.Compression)
	assert.Equal(t, "not reported by the node", answer.Encryption)
	assert.Equal(t, "full", answer.Type, "the type is the requested one when the answer has none")
}

func TestBackupCreate_EncryptKeyIsRefusedBeforeAnyClient(t *testing.T) {
	withBackupCreateGlobals(t)
	factoryCalled := false
	backupClientFactory = func() (BackupClient, error) {
		factoryCalled = true
		return &MockBackupClient{}, nil
	}

	cmd := newBackupCreateCommand()
	require.NoError(t, cmd.Flags().Set("encryption", "aes256"))
	require.NoError(t, cmd.Flags().Set("encrypt-key", "12345678901234567890123456789012"))
	err := runBackupCreateCommand(cmd, []string{"nightly"})

	require.Error(t, err)
	var cliErr *BackupCLIError
	assert.True(t, errors.As(err, &cliErr), "want a BackupCLIError, got %T", err)
	assert.Contains(t, err.Error(), "backup.encryption_key")
	assert.Contains(t, err.Error(), "the key was not sent")
	assert.False(t, factoryCalled, "the refusal comes before any client is built")
}
