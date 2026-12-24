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

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const pluginHostEnabledEnv = "QUICBAAS_PLUGIN_HOST_ENABLED"

func TestPluginHost_OffByDefault(t *testing.T) {
	require.False(t, Default().PluginHost.Enabled)
}

func TestPluginHost_FileSwitchesItOn(t *testing.T) {
	t.Setenv(pluginHostEnabledEnv, "")
	require.NoError(t, os.Unsetenv(pluginHostEnabledEnv))
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(path, []byte("plugin_host:\n  enabled: true\n"), 0o600))

	cfg, err := LoadFromFile(path)
	require.NoError(t, err)
	require.True(t, cfg.PluginHost.Enabled)
}

func TestPluginHost_EnvironmentSwitchesItOn(t *testing.T) {
	t.Setenv(pluginHostEnabledEnv, "true")

	cfg, err := NewLoader().Load(filepath.Join(t.TempDir(), "missing.yaml"))
	require.NoError(t, err)
	require.True(t, cfg.PluginHost.Enabled)
}

func TestPluginHost_CloneKeepsIt(t *testing.T) {
	cfg := Default()
	cfg.PluginHost.Enabled = true
	require.True(t, cfg.Clone().PluginHost.Enabled)
}
