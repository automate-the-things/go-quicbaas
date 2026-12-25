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
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

const objectStorageEnabledEnv = "QUICBAAS_OBJECTSTORAGE_ENABLED"

// unsetEnvForTest removes key from the environment for the duration of the
// test and restores its previous value afterwards.
func unsetEnvForTest(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "") // registers the restore of the previous value
	require.NoError(t, os.Unsetenv(key))
}

// TestParseSpecialEnvVars_ObjectStorageEnabledTrue pins that the daemon reads
// QUICBAAS_OBJECTSTORAGE_ENABLED: a node configured only by environment (as a
// container node is) must start object storage.
func TestParseSpecialEnvVars_ObjectStorageEnabledTrue(t *testing.T) {
	cfg = config.Default()
	cfg.ObjectStorage.Enabled = false
	t.Setenv(objectStorageEnabledEnv, "true")

	require.NoError(t, parseSpecialEnvVars())

	assert.True(t, cfg.ObjectStorage.Enabled,
		"QUICBAAS_OBJECTSTORAGE_ENABLED=true must enable object storage")
}

// TestParseSpecialEnvVars_ObjectStorageEnabledUnsetKeepsFile pins that an
// unset variable leaves the value from the configuration file alone.
func TestParseSpecialEnvVars_ObjectStorageEnabledUnsetKeepsFile(t *testing.T) {
	for _, fileValue := range []bool{true, false} {
		cfg = config.Default()
		cfg.ObjectStorage.Enabled = fileValue
		unsetEnvForTest(t, objectStorageEnabledEnv)

		require.NoError(t, parseSpecialEnvVars())

		assert.Equal(t, fileValue, cfg.ObjectStorage.Enabled,
			"an unset QUICBAAS_OBJECTSTORAGE_ENABLED must keep the file's value")
	}
}

// TestParseSpecialEnvVars_ObjectStorageEnabledFalseOverridesFile pins that
// "false" turns off object storage the configuration file turned on.
func TestParseSpecialEnvVars_ObjectStorageEnabledFalseOverridesFile(t *testing.T) {
	cfg = config.Default()
	cfg.ObjectStorage.Enabled = true
	t.Setenv(objectStorageEnabledEnv, "false")

	require.NoError(t, parseSpecialEnvVars())

	assert.False(t, cfg.ObjectStorage.Enabled,
		"QUICBAAS_OBJECTSTORAGE_ENABLED=false must override the file's true")
}

// TestParseSpecialEnvVars_ObjectStorageEnabledMalformed pins that a malformed
// value refuses the boot with an error that names the variable.
func TestParseSpecialEnvVars_ObjectStorageEnabledMalformed(t *testing.T) {
	cfg = config.Default()
	t.Setenv(objectStorageEnabledEnv, "maybe")

	err := parseSpecialEnvVars()

	require.Error(t, err)
	assert.Contains(t, err.Error(), objectStorageEnabledEnv)
}
