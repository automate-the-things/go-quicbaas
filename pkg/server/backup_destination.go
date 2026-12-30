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
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/backup"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

const (
	backupStoreLocal      = "local"
	backupStorageKey      = "backup.storage_config"
	backupDefaultPrefix   = "backups"
	backupBackendsKeyRoot = "object_storage.backends."
)

// backupBooleanSettings are the names of the settings a store reads as a
// boolean.
var backupBooleanSettings = map[string]bool{
	"use_ssl": true, "useSSL": true,
	"use_path_style": true, "force_path_style": true, "forcePathStyle": true,
}

// backupDestination returns the store type backups go to and every setting
// configured for it. storage_backend names an entry of
// object_storage.backends, whose own settings are used, or else a store type,
// whose settings are in backup.storage_config. "local" is always the type:
// it is the default, and its path stays the work directory, or a directory
// under the data directory, unless storage_config sets one. A required
// setting that is missing is an error that names its key; no error holds a
// setting's value.
func backupDestination(cfg *config.Config) (string, map[string]string, error) {
	name := cfg.Backup.StorageBackend
	if name == "" {
		name = backupStoreLocal
	}

	storeType, configured, keyRoot := name, cfg.Backup.StorageConfig, backupStorageKey
	if entry, ok := cfg.ObjectStorage.Backends[name]; ok && name != backupStoreLocal {
		entryKey := backupBackendsKeyRoot + name
		if entry == nil || entry.Type == "" {
			return "", nil, api.NewRequiredFieldError(entryKey + ".type")
		}
		if len(cfg.Backup.StorageConfig) > 0 {
			return "", nil, api.NewUnsupportedValueError("server.startBackupManager", backupStorageKey,
				"set together with a named backend (use "+entryKey+".config)")
		}
		storeType, configured, keyRoot = entry.Type, entry.Config, entryKey+".config"
	}
	storeType = strings.ToLower(storeType)

	settings := make(map[string]string, len(configured)+2)
	for key, value := range configured {
		// A YAML true loads as "1", which a store does not read as true.
		if on, err := strconv.ParseBool(value); err == nil && backupBooleanSettings[key] {
			value = strconv.FormatBool(on)
		}
		settings[key] = value
	}
	if settings["prefix"] == "" {
		settings["prefix"] = backupDefaultPrefix
	}
	if settings["path"] == "" && keyRoot == backupStorageKey && storeType == backupStoreLocal {
		settings["path"] = cfg.Backup.WorkDir
		if cfg.Backup.WorkDir == "" {
			settings["path"] = filepath.Join(cfg.Storage.DataDir, "backups")
		}
	}

	if missing := backup.MissingStorageSetting(storeType, settings); missing != "" {
		return "", nil, api.NewRequiredFieldError(keyRoot + "." + missing)
	}
	return storeType, settings, nil
}
