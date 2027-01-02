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

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestLoadFromFile_BackupStorageConfig proves the settings under
// backup.storage_config load as written, and that a ${NAME} is not expanded.
func TestLoadFromFile_BackupStorageConfig(t *testing.T) {
	t.Setenv("BACKUP_TEST_SECRET", "expanded")
	file := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(file, []byte(`
backup:
  storage_backend: s3
  storage_config:
    bucket: offsite
    region: eu-west-1
    secret_access_key: ${BACKUP_TEST_SECRET}
`), 0o600))

	cfg, err := LoadFromFile(file)

	require.NoError(t, err)
	require.Equal(t, "s3", cfg.Backup.StorageBackend)
	require.Equal(t, map[string]string{
		"bucket":            "offsite",
		"region":            "eu-west-1",
		"secret_access_key": "${BACKUP_TEST_SECRET}",
	}, cfg.Backup.StorageConfig)
}
