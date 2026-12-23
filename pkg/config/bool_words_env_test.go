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
