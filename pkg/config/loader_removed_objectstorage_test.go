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

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The old spelling of the variable that turns object storage on is refused,
// whatever it holds and with or without a configuration file, and the refusal
// names the variable to set in its place.
func TestLoad_RefusesTheOldObjectStorageVariable(t *testing.T) {
	const old = "QUICBAAS_OBJECTSTORAGE_ENABLED"
	for _, value := range []string{"true", "false", ""} {
		for _, file := range []string{"present", "missing"} {
			t.Run(old+"="+value+"/"+file, func(t *testing.T) {
				t.Setenv(old, value)
				path := filepath.Join(t.TempDir(), "quicbaas.yaml")
				if file == "present" {
					require.NoError(t, os.WriteFile(path, []byte("object_storage:\n  enabled: true\n"), 0o600))
				}

				_, err := NewLoader().Load(path)
				var removed *RemovedKeyError
				require.ErrorAs(t, err, &removed)
				require.ErrorIs(t, err, ErrRemovedKey)
				assert.Equal(t, old, removed.Variable)
				assert.Contains(t, err.Error(), old)
				assert.Contains(t, err.Error(), ObjectStorageEnabledEnv)
			})
		}
	}
}

// The current name alone is accepted.
func TestLoad_AcceptsTheObjectStorageVariable(t *testing.T) {
	t.Setenv(ObjectStorageEnabledEnv, "true")
	cfg, err := NewLoader().Load(filepath.Join(t.TempDir(), "absent.yaml"))
	require.NoError(t, err)
	assert.True(t, cfg.ObjectStorage.Enabled)
}
