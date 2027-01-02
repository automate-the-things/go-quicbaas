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
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeObjectStorageFile writes a configuration file that turns object storage
// off, or returns the path of a file that does not exist.
func writeObjectStorageFile(t *testing.T, present bool) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	if present {
		require.NoError(t, os.WriteFile(path, []byte("object_storage:\n  enabled: false\n"), 0o600))
	}
	return path
}

// The current name alone is accepted.
func TestLoad_AcceptsTheObjectStorageVariable(t *testing.T) {
	t.Setenv(ObjectStorageEnabledEnv, "true")
	cfg, err := NewLoader().Load(filepath.Join(t.TempDir(), "absent.yaml"))
	require.NoError(t, err)
	assert.True(t, cfg.ObjectStorage.Enabled)
}

// Either name alone, or both when they say the same in any spelling, turns
// object storage on, with and without a configuration file that turns it off.
func TestLoad_ObjectStorageVariables(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"short name":              {"QUICBAAS_OBJECTSTORAGE_ENABLED": "true"},
		"short name, a word":      {"QUICBAAS_OBJECTSTORAGE_ENABLED": "yes"},
		"long name":               {"QUICBAAS_OBJECT_STORAGE_ENABLED": "true"},
		"both agree":              {"QUICBAAS_OBJECTSTORAGE_ENABLED": "true", "QUICBAAS_OBJECT_STORAGE_ENABLED": "true"},
		"both agree, other words": {"QUICBAAS_OBJECTSTORAGE_ENABLED": "1", "QUICBAAS_OBJECT_STORAGE_ENABLED": "ON"},
		"the other one is empty":  {"QUICBAAS_OBJECTSTORAGE_ENABLED": "true", "QUICBAAS_OBJECT_STORAGE_ENABLED": ""},
	} {
		for _, file := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/file=%t", name, file), func(t *testing.T) {
				for variable, value := range env {
					t.Setenv(variable, value)
				}
				cfg, err := NewLoader().Load(writeObjectStorageFile(t, file))
				require.NoError(t, err)
				assert.True(t, cfg.ObjectStorage.Enabled)
			})
		}
	}
}

// Two names with different values are refused, naming both, and neither
// variable nor the configuration is changed.
func TestLoad_RefusesConflictingObjectStorageVariables(t *testing.T) {
	for _, values := range [][2]string{{"true", "false"}, {"off", "on"}} {
		for _, file := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s and %s/file=%t", values[0], values[1], file), func(t *testing.T) {
				t.Setenv(ObjectStorageEnabledShortEnv, values[0])
				t.Setenv(ObjectStorageEnabledEnv, values[1])

				_, err := NewLoader().Load(writeObjectStorageFile(t, file))
				var conflict *ConflictingEnvError
				require.ErrorAs(t, err, &conflict)
				require.ErrorIs(t, err, ErrConflictingEnv)
				assert.Contains(t, err.Error(), ObjectStorageEnabledShortEnv+`="`+values[0]+`"`)
				assert.Contains(t, err.Error(), ObjectStorageEnabledEnv+`="`+values[1]+`"`)
				assert.Equal(t, values[1], os.Getenv(ObjectStorageEnabledEnv))

				cfg := Default()
				cfg.ObjectStorage.Enabled = true
				require.ErrorIs(t, ApplyObjectStorageEnv(cfg), ErrConflictingEnv)
				assert.True(t, cfg.ObjectStorage.Enabled)
			})
		}
	}
}

// A malformed value is refused by the name of the variable that holds it, also
// when the other name holds a boolean.
func TestLoad_MalformedObjectStorageVariableNamesItself(t *testing.T) {
	t.Setenv(ObjectStorageEnabledShortEnv, "maybe")
	t.Setenv(ObjectStorageEnabledEnv, "true")
	_, err := NewLoader().Load(writeObjectStorageFile(t, true))
	var invalid *InvalidEnvValueError
	require.ErrorAs(t, err, &invalid)
	assert.Equal(t, ObjectStorageEnabledShortEnv, invalid.Name)
	assert.Equal(t, "maybe", invalid.Value)
}
