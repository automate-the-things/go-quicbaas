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

// TestObjectStorageEnabledEnv_Name pins the one name of the setting: the key
// object_storage.enabled under the QUICBAAS prefix, "." replaced by "_".
func TestObjectStorageEnabledEnv_Name(t *testing.T) {
	assert.Equal(t, "QUICBAAS_OBJECT_STORAGE_ENABLED", config.ObjectStorageEnabledEnv)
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
// with a file that sets each bound enable key and the opposite word in the
// environment: yes, on and YES enable the key and no and off disable it, as
// they do for every boolean key the daemon decodes.
func TestInitConfig_BoolWordsFromEnvironment(t *testing.T) {
	origCfg, origLog, origCfgFile := cfg, log, cfgFile
	defer func() {
		cfg, log, cfgFile = origCfg, origLog, origCfgFile
		viper.Reset()
	}()

	keys := []struct {
		section string
		env     string
		got     func(*config.Config) bool
	}{
		{"object_storage", config.ObjectStorageEnabledEnv, func(c *config.Config) bool { return c.ObjectStorage.Enabled }},
		{"timeseries", "QUICBAAS_TIMESERIES_ENABLED", func(c *config.Config) bool { return c.TimeSeries.Enabled }},
		{"vector", "QUICBAAS_VECTOR_ENABLED", func(c *config.Config) bool { return c.Vector.Enabled }},
		{"backup", "QUICBAAS_BACKUP_ENABLED", func(c *config.Config) bool { return c.Backup.Enabled }},
	}
	for _, key := range keys {
		for _, tc := range []struct {
			value string
			want  bool
		}{{"yes", true}, {"on", true}, {"YES", true}, {"no", false}, {"off", false}} {
			t.Run(key.section+"/"+tc.value, func(t *testing.T) {
				file := fmt.Sprintf("logging:\n  level: error\n  output: stdout\n%s:\n  enabled: %t\n", key.section, !tc.want)
				path := filepath.Join(t.TempDir(), "quicbaas.yaml")
				require.NoError(t, os.WriteFile(path, []byte(file), 0o600))
				t.Setenv(key.env, tc.value)

				cfgFile = path
				viper.Reset()
				initConfig()

				assert.Equal(t, tc.want, key.got(cfg), "%s=%s over a file with enabled: %t", key.env, tc.value, !tc.want)
			})
		}
	}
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
