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
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// integrationComposeFile is the compose file whose nodes the cli integration
// shards drive.
const integrationComposeFile = "../../test/integration/docker-compose.integration.yml"

// TestObjectStorageEnabledEnv_Name pins the two names of the setting: the key
// object_storage.enabled under the QUICBAAS prefix, "." replaced by "_", and
// the short one.
func TestObjectStorageEnabledEnv_Name(t *testing.T) {
	assert.Equal(t, "QUICBAAS_OBJECT_STORAGE_ENABLED", config.ObjectStorageEnabledEnv)
	assert.Equal(t, "QUICBAAS_OBJECTSTORAGE_ENABLED", config.ObjectStorageEnabledShortEnv)
}

// TestInitConfig_ObjectStorageEnabledFromEnvironment starts the daemon's
// configuration the way a cluster node is started in CI: a config file that
// does not mention object_storage, and the setting in the environment only.
// Before the fix the daemon never read the variable and the node logged
// "Object storage not configured".
func TestInitConfig_ObjectStorageEnabledFromEnvironment(t *testing.T) {
	origCfg, origLog, origCfgFile := cfg, log, cfgFile
	defer func() {
		cfg, log, cfgFile = origCfg, origLog, origCfgFile
		viper.Reset()
	}()

	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(path, []byte("logging:\n  level: error\n  output: stdout\n"), 0o600))
	t.Setenv(config.ObjectStorageEnabledEnv, "true")

	cfgFile = path
	viper.Reset()
	initConfig()

	assert.True(t, cfg.ObjectStorage.Enabled, "%s=true did not enable object storage on the daemon", config.ObjectStorageEnabledEnv)
}

// TestInitConfig_ObjectStorageEnvOverridesFile checks the environment wins
// over a file that turns object storage off.
func TestInitConfig_ObjectStorageEnvOverridesFile(t *testing.T) {
	origCfg, origLog, origCfgFile := cfg, log, cfgFile
	defer func() {
		cfg, log, cfgFile = origCfg, origLog, origCfgFile
		viper.Reset()
	}()

	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(path, []byte("logging:\n  level: error\n  output: stdout\nobject_storage:\n  enabled: false\n"), 0o600))
	t.Setenv(config.ObjectStorageEnabledEnv, "true")

	cfgFile = path
	viper.Reset()
	initConfig()

	assert.True(t, cfg.ObjectStorage.Enabled)
}

// TestInitConfig_BoolWordsFromEnvironment starts the daemon's configuration
// with a file that sets object_storage.enabled and the opposite word in the
// environment: yes, on and YES enable it and no and off disable it.
func TestInitConfig_BoolWordsFromEnvironment(t *testing.T) {
	origCfg, origLog, origCfgFile := cfg, log, cfgFile
	defer func() {
		cfg, log, cfgFile = origCfg, origLog, origCfgFile
		viper.Reset()
	}()

	for _, tc := range []struct {
		value string
		want  bool
	}{{"yes", true}, {"on", true}, {"YES", true}, {"no", false}, {"off", false}} {
		t.Run(tc.value, func(t *testing.T) {
			file := fmt.Sprintf("logging:\n  level: error\n  output: stdout\nobject_storage:\n  enabled: %t\n", !tc.want)
			path := filepath.Join(t.TempDir(), "quicbaas.yaml")
			require.NoError(t, os.WriteFile(path, []byte(file), 0o600))
			t.Setenv(config.ObjectStorageEnabledEnv, tc.value)

			cfgFile = path
			viper.Reset()
			initConfig()

			assert.Equal(t, tc.want, cfg.ObjectStorage.Enabled, "%s=%s over a file with enabled: %t", config.ObjectStorageEnabledEnv, tc.value, !tc.want)
		})
	}
}

// TestInitConfig_MalformedObjectStorageEnvRefusesBoot drives initConfig with
// a word that is no boolean over a file that names the key, in a subprocess
// because that path exits. The refusal names the variable.
func TestInitConfig_MalformedObjectStorageEnvRefusesBoot(t *testing.T) {
	if os.Getenv("TEST_SUBPROCESS") == "1" {
		cfgFile = os.Getenv("TEST_SUBPROCESS_CONFIG")
		initConfig()
		return
	}

	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(path, []byte("object_storage:\n  enabled: false\n"), 0o600))

	cmd := exec.Command(os.Args[0], "-test.run=^TestInitConfig_MalformedObjectStorageEnvRefusesBoot$")
	cmd.Env = append(os.Environ(), "TEST_SUBPROCESS=1", "TEST_SUBPROCESS_CONFIG="+path, config.ObjectStorageEnabledEnv+"=maybe")
	output, err := cmd.CombinedOutput()

	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr, "the daemon accepted a malformed value")
	assert.Equal(t, 1, exitErr.ExitCode())
	assert.Contains(t, string(output), "Invalid configuration: ")
	assert.Contains(t, string(output), config.ObjectStorageEnabledEnv+`="maybe"`)
}

// startInitConfig runs initConfig in a subprocess of the named test over a
// file that turns object storage off, with env added to the environment. It
// returns what the process printed and its exit error.
func startInitConfig(t *testing.T, env ...string) (string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(path, []byte("logging:\n  level: error\n  output: stdout\nobject_storage:\n  enabled: false\n"), 0o600))
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(append(os.Environ(), "TEST_SUBPROCESS=1", "TEST_SUBPROCESS_CONFIG="+path), env...)
	output, err := cmd.CombinedOutput()
	return string(output), err
}

// TestInitConfig_ShortObjectStorageEnvStarts starts the daemon's configuration
// with QUICBAAS_OBJECTSTORAGE_ENABLED, the name the deployment guide gives, in
// a subprocess because a refusal exits: the daemon starts, object storage on.
func TestInitConfig_ShortObjectStorageEnvStarts(t *testing.T) {
	if os.Getenv("TEST_SUBPROCESS") == "1" {
		cfgFile = os.Getenv("TEST_SUBPROCESS_CONFIG")
		initConfig()
		fmt.Printf("object storage enabled: %t\n", cfg.ObjectStorage.Enabled)
		return
	}
	output, err := startInitConfig(t, "QUICBAAS_OBJECTSTORAGE_ENABLED=true")
	require.NoError(t, err, "the daemon refused the documented name: %s", output)
	assert.Contains(t, output, "object storage enabled: true")
}

// TestInitConfig_ConflictingObjectStorageEnvRefusesBoot gives the two names
// different values: the daemon refuses to start and names both.
func TestInitConfig_ConflictingObjectStorageEnvRefusesBoot(t *testing.T) {
	if os.Getenv("TEST_SUBPROCESS") == "1" {
		cfgFile = os.Getenv("TEST_SUBPROCESS_CONFIG")
		initConfig()
		return
	}
	output, err := startInitConfig(t, "QUICBAAS_OBJECTSTORAGE_ENABLED=true", "QUICBAAS_OBJECT_STORAGE_ENABLED=false")
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr, "the daemon started with two different values")
	assert.Equal(t, 1, exitErr.ExitCode())
	assert.Contains(t, output, "Invalid configuration: ")
	assert.Contains(t, output, `QUICBAAS_OBJECTSTORAGE_ENABLED="true"`)
	assert.Contains(t, output, `QUICBAAS_OBJECT_STORAGE_ENABLED="false"`)
}

// TestParseSpecialEnvVars_ObjectStorage covers the parse: truthy, falsy and a
// malformed value, which fails start-up naming the variable.
func TestParseSpecialEnvVars_ObjectStorage(t *testing.T) {
	origCfg := cfg
	defer func() { cfg = origCfg }()

	for _, tc := range []struct {
		value string
		want  bool
	}{{"true", true}, {"1", true}, {"yes", true}, {"false", false}, {"no", false}} {
		t.Run(tc.value, func(t *testing.T) {
			cfg = config.Default()
			cfg.ObjectStorage.Enabled = !tc.want
			t.Setenv(config.ObjectStorageEnabledEnv, tc.value)
			require.NoError(t, parseSpecialEnvVars())
			assert.Equal(t, tc.want, cfg.ObjectStorage.Enabled)
		})
	}

	t.Run("malformed", func(t *testing.T) {
		cfg = config.Default()
		t.Setenv(config.ObjectStorageEnabledEnv, "s3")
		err := parseSpecialEnvVars()
		require.ErrorIs(t, err, config.ErrInvalidEnvValue)
		assert.Contains(t, err.Error(), config.ObjectStorageEnabledEnv)
	})
}

// TestIntegrationCompose_ObjectStorageEnvIsTheDaemonsName is the check that
// would have caught #1673: the integration nodes enabled object storage with
// QUICBAAS_OBJECTSTORAGE_ENABLED, a name quicbaasd did not read, so every node
// ran without the service. Every object storage enable variable the compose
// file sets must be the one the daemon reads.
func TestIntegrationCompose_ObjectStorageEnvIsTheDaemonsName(t *testing.T) {
	f, err := os.Open(integrationComposeFile)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()

	found := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		entry := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(entry, "- QUICBAAS_") {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimPrefix(entry, "- "), "=")
		if !strings.Contains(name, "OBJECT") || !strings.HasSuffix(name, "_ENABLED") {
			continue
		}
		found++
		assert.Equal(t, config.ObjectStorageEnabledEnv, name, "compose sets %s, which quicbaasd does not read", name)
	}
	require.NoError(t, sc.Err())
	require.NotZero(t, found, "no node in %s enables object storage; the cli object tests need it", integrationComposeFile)
}
