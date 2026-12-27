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
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// backupTestCredential stands for every credential in these tests: no error
// may contain it.
const backupTestCredential = "credential-that-stays-out-of-errors"

// newBackupDestinationServer returns a server with the backup service on, no
// encryption, and an empty data directory.
func newBackupDestinationServer(t *testing.T) *Server {
	t.Helper()
	srv := withTempServer(t)
	srv.config.Backup = config.BackupConfig{
		Enabled:           true,
		DefaultEncryption: "none",
	}
	srv.config.ObjectStorage.Backends = nil
	srv.config.Storage.DataDir = t.TempDir()
	return srv
}

// TestStartBackupManager_MissingCloudSettingStopsTheStart proves a cloud
// destination with a required setting missing stops the start with an error
// that names the key and holds no credential.
func TestStartBackupManager_MissingCloudSettingStopsTheStart(t *testing.T) {
	tests := []struct {
		name     string
		backend  string
		settings map[string]string
		wantKey  string
	}{
		{"s3 bucket", "s3", map[string]string{"region": "eu-west-1", "access_key_id": "id", "secret_access_key": backupTestCredential}, "backup.storage_config.bucket"},
		{"minio endpoint", "minio", map[string]string{"bucket": "b", "access_key": "id", "secret_key": backupTestCredential}, "backup.storage_config.endpoint"},
		{"gcs bucket", "gcs", nil, "backup.storage_config.bucket"},
		{"azure container", "azure", map[string]string{"account_name": "a", "account_key": backupTestCredential}, "backup.storage_config.container"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newBackupDestinationServer(t)
			srv.config.Backup.StorageBackend = tt.backend
			srv.config.Backup.StorageConfig = tt.settings

			err := srv.startBackupManager()

			require.ErrorContains(t, err, tt.wantKey)
			require.NotContains(t, err.Error(), backupTestCredential)
			require.Nil(t, srv.backupManager)
		})
	}
}

// TestStartBackupManager_DefaultEncryptionValues proves the daemon starts
// only with an encryption it knows: any other value is refused with the list
// of valid ones, and an empty value is none.
func TestStartBackupManager_DefaultEncryptionValues(t *testing.T) {
	tests := []struct {
		value string
		valid bool
	}{
		{"", true},
		{"none", true},
		{"aes-256-gcm", true},
		{"AES-256-GCM", false},
		{"aes256", false},
		{"chacha20", false},
	}
	for _, tt := range tests {
		t.Run("value "+tt.value, func(t *testing.T) {
			srv := newBackupDestinationServer(t)
			srv.config.Backup.DefaultEncryption = tt.value
			srv.config.Backup.EncryptionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))

			err := srv.startBackupManager()
			t.Cleanup(func() { _ = srv.stopBackupManager() })

			if tt.valid {
				require.NoError(t, err)
				require.NotNil(t, srv.backupManager)
				return
			}
			require.ErrorContains(t, err,
				"unsupported backup.default_encryption: "+tt.value+" (supported: none, aes-256-gcm)")
			require.Nil(t, srv.backupManager)
		})
	}
}

// TestStartBackupManager_LocalDestinationPath proves which directory the
// local store opens.
func TestStartBackupManager_LocalDestinationPath(t *testing.T) {
	tests := []struct {
		name  string
		setup func(cfg *config.Config, dir string)
	}{
		{"storage_config path", func(cfg *config.Config, dir string) {
			cfg.Backup.StorageBackend = "local"
			cfg.Backup.StorageConfig = map[string]string{"path": dir}
		}},
		{"named backend path", func(cfg *config.Config, dir string) {
			cfg.Backup.StorageBackend = "archive"
			cfg.ObjectStorage.Backends = map[string]*config.StorageBackendConfig{
				"archive": {Type: "local", Config: map[string]string{"path": dir}},
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newBackupDestinationServer(t)
			dir := filepath.Join(t.TempDir(), "archive")
			tt.setup(srv.config, dir)

			require.NoError(t, srv.startBackupManager())
			t.Cleanup(func() { _ = srv.stopBackupManager() })

			_, err := os.Stat(dir)
			require.NoError(t, err, "the store opens the configured directory")
		})
	}
}
