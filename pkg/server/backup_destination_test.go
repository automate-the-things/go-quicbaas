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
	"maps"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// backupStoreCases holds, per store, a complete set of settings and the keys
// it cannot do without.
var backupStoreCases = []struct {
	store    string
	complete map[string]string
	required []string
}{
	{
		store: "s3",
		complete: map[string]string{
			"bucket": "b", "region": "eu-west-1", "endpoint": "https://s3.example.com",
			"access_key": "id", "secret_key": backupTestCredential,
			"use_path_style": "true", "prefix": "prod",
		},
		required: []string{"bucket", "region", "access_key", "secret_key"},
	},
	{
		store: "minio",
		complete: map[string]string{
			"endpoint": "minio.example.com:9000", "bucket": "b",
			"access_key": "id", "secret_key": backupTestCredential,
			"use_ssl": "true", "prefix": "prod",
		},
		required: []string{"endpoint", "bucket", "access_key", "secret_key"},
	},
	{
		store:    "gcs",
		complete: map[string]string{"bucket": "b", "prefix": "prod"},
		required: []string{"bucket"},
	},
	{
		store: "azure",
		complete: map[string]string{
			"container": "c", "account_name": "a", "account_key": backupTestCredential,
			"prefix": "prod",
		},
		required: []string{"container", "account_name", "account_key"},
	},
}

// TestBackupDestination_PerStore proves, for every cloud store, that a
// complete destination is handed on whole and that each required key, when
// missing or empty, is named by the error, whether the settings are in
// backup.storage_config or in a named backend.
func TestBackupDestination_PerStore(t *testing.T) {
	sources := []struct {
		name    string
		keyRoot string
		build   func(store string, settings map[string]string) *config.Config
	}{
		{"storage_config", "backup.storage_config.", func(store string, settings map[string]string) *config.Config {
			return &config.Config{Backup: config.BackupConfig{StorageBackend: store, StorageConfig: settings}}
		}},
		{"named backend", "object_storage.backends.offsite.config.", func(store string, settings map[string]string) *config.Config {
			cfg := &config.Config{Backup: config.BackupConfig{StorageBackend: "offsite"}}
			cfg.ObjectStorage.Backends = map[string]*config.StorageBackendConfig{
				"offsite": {Type: store, Config: settings},
			}
			return cfg
		}},
	}
	for _, source := range sources {
		for _, tc := range backupStoreCases {
			t.Run(source.name+"/"+tc.store+"/complete", func(t *testing.T) {
				store, settings, err := backupDestination(source.build(tc.store, maps.Clone(tc.complete)))
				require.NoError(t, err)
				require.Equal(t, tc.store, store)
				require.Equal(t, tc.complete, settings)
			})
			for _, key := range tc.required {
				t.Run(source.name+"/"+tc.store+"/no "+key, func(t *testing.T) {
					settings := maps.Clone(tc.complete)
					delete(settings, key)
					_, _, err := backupDestination(source.build(tc.store, settings))
					require.ErrorContains(t, err, source.keyRoot+key+" is required")
					require.NotContains(t, err.Error(), backupTestCredential)

					settings[key] = ""
					_, _, err = backupDestination(source.build(tc.store, settings))
					require.ErrorContains(t, err, source.keyRoot+key+" is required")
				})
			}
		}
	}
}

// TestBackupDestination_KeyAliases proves the other documented names of a
// setting satisfy it and are handed on as written.
func TestBackupDestination_KeyAliases(t *testing.T) {
	want := map[string]string{
		"bucket": "b", "region": "eu-west-1", "prefix": "backups",
		"access_key_id": "id", "secret_access_key": backupTestCredential,
	}
	configured := maps.Clone(want)
	delete(configured, "prefix")

	_, settings, err := backupDestination(&config.Config{
		Backup: config.BackupConfig{StorageBackend: "S3", StorageConfig: configured},
	})

	require.NoError(t, err)
	require.Equal(t, want, settings)
	require.NotContains(t, configured, "prefix", "the configuration itself is not changed")
}

// TestBackupDestination_BooleanSettings proves a boolean reaches the store as
// "true" or "false": a YAML true loads as "1", which a store does not read as
// true. Other settings and a value that is no boolean stay as written.
func TestBackupDestination_BooleanSettings(t *testing.T) {
	_, settings, err := backupDestination(&config.Config{Backup: config.BackupConfig{
		StorageBackend: "s3",
		StorageConfig: map[string]string{
			"bucket": "1", "region": "eu-west-1",
			"use_path_style": "1", "use_ssl": "0", "forcePathStyle": "maybe",
		},
	}})

	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"bucket": "1", "region": "eu-west-1", "prefix": "backups",
		"use_path_style": "true", "use_ssl": "false", "forcePathStyle": "maybe",
	}, settings)
}

// TestBackupDestination_S3WithoutStaticKeys proves S3 needs no static keys:
// the AWS credential chain supplies them.
func TestBackupDestination_S3WithoutStaticKeys(t *testing.T) {
	_, _, err := backupDestination(&config.Config{Backup: config.BackupConfig{
		StorageBackend: "s3",
		StorageConfig:  map[string]string{"bucket": "b", "region": "eu-west-1"},
	}})
	require.NoError(t, err)
}

// TestBackupDestination_Local proves the local store keeps its directory,
// also when a named backend is called "local".
func TestBackupDestination_Local(t *testing.T) {
	tests := []struct {
		name     string
		backend  string
		workDir  string
		settings map[string]string
		want     string
	}{
		{"default", "", "", nil, "/data/backups"},
		{"work directory", "local", "/work", nil, "/work"},
		{"storage_config path", "local", "/work", map[string]string{"path": "/archive"}, "/archive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{Backup: config.BackupConfig{
				StorageBackend: tt.backend, WorkDir: tt.workDir, StorageConfig: tt.settings,
			}}
			cfg.Storage.DataDir = "/data"
			cfg.ObjectStorage.Backends = map[string]*config.StorageBackendConfig{
				"local": {Type: "local", Config: map[string]string{"path": "/objects"}},
			}

			store, settings, err := backupDestination(cfg)

			require.NoError(t, err)
			require.Equal(t, "local", store)
			require.Equal(t, map[string]string{"path": tt.want, "prefix": "backups"}, settings)
		})
	}
}

// TestBackupDestination_NamedBackendRefusals proves a named backend that
// cannot be used is refused with the key to correct.
func TestBackupDestination_NamedBackendRefusals(t *testing.T) {
	tests := []struct {
		name     string
		entry    *config.StorageBackendConfig
		settings map[string]string
		want     string
	}{
		{"no entry", nil, nil, "object_storage.backends.offsite.type is required"},
		{"no type", &config.StorageBackendConfig{}, nil, "object_storage.backends.offsite.type is required"},
		{"local without a path", &config.StorageBackendConfig{Type: "local"}, nil, "object_storage.backends.offsite.config.path is required"},
		{
			"storage_config as well", &config.StorageBackendConfig{Type: "gcs", Config: map[string]string{"bucket": "b"}},
			map[string]string{"secret_key": backupTestCredential}, "unsupported backup.storage_config",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{Backup: config.BackupConfig{StorageBackend: "offsite", StorageConfig: tt.settings}}
			cfg.ObjectStorage.Backends = map[string]*config.StorageBackendConfig{"offsite": tt.entry}

			_, _, err := backupDestination(cfg)

			require.ErrorContains(t, err, tt.want)
			require.NotContains(t, err.Error(), backupTestCredential)
		})
	}
}
