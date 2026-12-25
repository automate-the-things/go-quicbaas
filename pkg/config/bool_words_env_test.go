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
	"time"

	"github.com/stretchr/testify/require"
)

func writeBoolWordsConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

// The words yes, on, no and off, in any case, set object_storage.enabled
// from the environment over a file that names the key; a word that is no
// boolean is refused.
func TestLoaderLoad_ObjectStorageEnabledBoolWords(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{{"yes", true}, {"on", true}, {"YES", true}, {"no", false}, {"off", false}} {
		t.Run(tc.value, func(t *testing.T) {
			path := writeBoolWordsConfig(t, "object_storage:\n  enabled: false\n")
			if !tc.want {
				path = writeBoolWordsConfig(t, "object_storage:\n  enabled: true\n")
			}
			t.Setenv(ObjectStorageEnabledEnv, tc.value)
			cfg, err := NewLoader().Load(path)
			require.NoError(t, err)
			require.Equal(t, tc.want, cfg.ObjectStorage.Enabled)
		})
	}

	t.Run("maybe", func(t *testing.T) {
		path := writeBoolWordsConfig(t, "object_storage:\n  enabled: false\n")
		t.Setenv(ObjectStorageEnabledEnv, "maybe")
		cfg, err := NewLoader().Load(path)
		require.Error(t, err)
		require.Nil(t, cfg)
	})
}

// The words are normalized for the object storage variable alone: it is
// rewritten to true or false, an unset or empty one stays as it is, and a
// word that is no boolean is refused by name and left alone.
func TestNormalizeObjectStorageEnv(t *testing.T) {
	for value, want := range map[string]string{
		"yes": "true", "on": "true", "YES": "true", "1": "true", "true": "true",
		"no": "false", "off": "false", "Off": "false", "0": "false", "false": "false",
		"": "",
	} {
		t.Run("value "+value, func(t *testing.T) {
			t.Setenv(ObjectStorageEnabledEnv, value)
			t.Setenv("QUICBAAS_BACKUP_ENABLED", "yes")
			require.NoError(t, NormalizeObjectStorageEnv())
			require.Equal(t, want, os.Getenv(ObjectStorageEnabledEnv))
			require.Equal(t, "yes", os.Getenv("QUICBAAS_BACKUP_ENABLED"), "another variable was rewritten")
		})
	}

	t.Run("unset", func(t *testing.T) {
		t.Setenv(ObjectStorageEnabledEnv, "") // restores the caller's value
		require.NoError(t, os.Unsetenv(ObjectStorageEnabledEnv))
		require.NoError(t, NormalizeObjectStorageEnv())
		_, set := os.LookupEnv(ObjectStorageEnabledEnv)
		require.False(t, set)
	})

	t.Run("maybe", func(t *testing.T) {
		t.Setenv(ObjectStorageEnabledEnv, "maybe")
		var envErr *InvalidEnvValueError
		require.ErrorAs(t, NormalizeObjectStorageEnv(), &envErr)
		require.Equal(t, ObjectStorageEnabledEnv, envErr.Name)
		require.Equal(t, "maybe", os.Getenv(ObjectStorageEnabledEnv))
	})
}

// A malformed value over a file that names the key is refused by the
// variable's name, not by the decoder's.
func TestLoaderLoad_ObjectStorageEnabledMalformedNamesVariable(t *testing.T) {
	path := writeBoolWordsConfig(t, "object_storage:\n  enabled: false\n")
	t.Setenv(ObjectStorageEnabledEnv, "maybe")
	_, err := NewLoader().Load(path)
	var envErr *InvalidEnvValueError
	require.ErrorAs(t, err, &envErr)
	require.Equal(t, ObjectStorageEnabledEnv, envErr.Name)
	require.Equal(t, "maybe", envErr.Value)
}

// No other boolean takes the words: a quoted word in the file is refused for
// any key, object_storage.enabled included, and so is another key's variable
// over a file that names the key.
func TestLoaderLoad_BoolWordsElsewhereRefused(t *testing.T) {
	for _, file := range []string{
		"backup:\n  enabled: \"off\"\n",
		"timeseries:\n  enabled: \"yes\"\n",
		"object_storage:\n  enabled: \"off\"\n",
	} {
		t.Run(file, func(t *testing.T) {
			cfg, err := NewLoader().Load(writeBoolWordsConfig(t, file))
			require.ErrorContains(t, err, "enabled")
			require.Nil(t, cfg)
		})
	}

	t.Run("another variable", func(t *testing.T) {
		t.Setenv("QUICBAAS_BACKUP_ENABLED", "off")
		cfg, err := NewLoader().Load(writeBoolWordsConfig(t, "backup:\n  enabled: true\n"))
		require.Error(t, err)
		require.Nil(t, cfg)
	})
}

// A duration and a comma list set from the environment over the file still
// decode alongside the boolean words.
func TestLoaderLoad_DurationAndListFromEnvironmentOverFile(t *testing.T) {
	path := writeBoolWordsConfig(t, "orchestration:\n  heartbeat_timeout: 5s\nserver:\n  embedded_fleet_node:\n    backends: [ollama]\n")
	t.Setenv("QUICBAAS_ORCHESTRATION_HEARTBEAT_TIMEOUT", "11s")
	t.Setenv("QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_BACKENDS", "ollama,openai")
	cfg, err := NewLoader().Load(path)
	require.NoError(t, err)
	require.Equal(t, 11*time.Second, cfg.Orchestration.HeartbeatTimeout)
	require.Equal(t, []string{"ollama", "openai"}, cfg.Server.EmbeddedFleetNode.Backends)
}
