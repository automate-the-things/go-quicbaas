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

const objectStorageEnabledEnv = config.ObjectStorageEnabledEnv

// unsetEnvForTest removes key from the environment for the duration of the
// test and restores its previous value afterwards.
func unsetEnvForTest(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "") // registers the restore of the previous value
	require.NoError(t, os.Unsetenv(key))
}

// useDefaultConfig sets the package's cfg to a default configuration with
// object storage enabled as given, and restores the previous cfg when the
// test ends.
func useDefaultConfig(t *testing.T, objectStorageEnabled bool) {
	t.Helper()
	orig := cfg
	t.Cleanup(func() { cfg = orig })
	cfg = config.Default()
	cfg.ObjectStorage.Enabled = objectStorageEnabled
}

// TestParseSpecialEnvVars_ObjectStorageEnabledTrue pins that the daemon reads
// config.ObjectStorageEnabledEnv: a node configured only by environment (as a
// container node is) must start object storage.
func TestParseSpecialEnvVars_ObjectStorageEnabledTrue(t *testing.T) {
	useDefaultConfig(t, false)
	t.Setenv(objectStorageEnabledEnv, "true")

	require.NoError(t, parseSpecialEnvVars())

	assert.True(t, cfg.ObjectStorage.Enabled,
		"%s=true must enable object storage", objectStorageEnabledEnv)
}

// TestParseSpecialEnvVars_ObjectStorageEnabledUnsetKeepsFile pins that an
// unset variable leaves the value from the configuration file alone.
func TestParseSpecialEnvVars_ObjectStorageEnabledUnsetKeepsFile(t *testing.T) {
	for _, fileValue := range []bool{true, false} {
		useDefaultConfig(t, fileValue)
		unsetEnvForTest(t, objectStorageEnabledEnv)

		require.NoError(t, parseSpecialEnvVars())

		assert.Equal(t, fileValue, cfg.ObjectStorage.Enabled,
			"an unset %s must keep the file's value", objectStorageEnabledEnv)
	}
}

// TestParseSpecialEnvVars_ObjectStorageEnabledFalseOverridesFile pins that
// "false" turns off object storage the configuration file turned on.
func TestParseSpecialEnvVars_ObjectStorageEnabledFalseOverridesFile(t *testing.T) {
	useDefaultConfig(t, true)
	t.Setenv(objectStorageEnabledEnv, "false")

	require.NoError(t, parseSpecialEnvVars())

	assert.False(t, cfg.ObjectStorage.Enabled,
		"%s=false must override the file's true", objectStorageEnabledEnv)
}

// TestParseSpecialEnvVars_ObjectStorageEnabledMalformed pins that a malformed
// value refuses the boot with an error that names the variable.
func TestParseSpecialEnvVars_ObjectStorageEnabledMalformed(t *testing.T) {
	useDefaultConfig(t, false)
	t.Setenv(objectStorageEnabledEnv, "maybe")

	err := parseSpecialEnvVars()

	require.Error(t, err)
	assert.Contains(t, err.Error(), objectStorageEnabledEnv)
}
