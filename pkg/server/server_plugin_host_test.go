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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginhost"
)

// TestNewServer_PluginHostSwitch proves direct server construction refuses
// plugin_host.enabled in a build without the plugin host, before any write,
// and constructs in every other case.
func TestNewServer_PluginHostSwitch(t *testing.T) {
	const env = "QUICBAAS_PLUGIN_HOST_ENABLED"
	t.Setenv(env, "")
	require.NoError(t, os.Unsetenv(env))

	for name, tc := range map[string]struct {
		block   string
		enabled bool
	}{
		"on":    {block: "plugin_host:\n  enabled: true\n", enabled: true},
		"off":   {block: "plugin_host:\n  enabled: false\n"},
		"unset": {},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			dataDir := filepath.Join(dir, "data")
			configFile := filepath.Join(dir, "quicbaas.yaml")
			content := "server:\n  embedded: true\nstorage:\n  data_dir: " + dataDir + "\n" + tc.block
			require.NoError(t, os.WriteFile(configFile, []byte(content), 0o600))
			cfg, err := config.LoadFromFile(configFile)
			require.NoError(t, err)
			require.Equal(t, tc.enabled, cfg.PluginHost.Enabled)

			srv, err := NewServer(cfg)
			if !tc.enabled || pluginhost.Enabled {
				require.NoError(t, err)
				require.NotNil(t, srv)
				return
			}
			require.Error(t, err)
			require.Nil(t, srv)
			var qbErr *errors.QBError
			require.ErrorAs(t, err, &qbErr)
			require.Equal(t, errors.ErrInvalidInput, qbErr.Code)
			require.ErrorIs(t, err, pluginhost.ErrNotBuilt)
			require.Contains(t, err.Error(), "plugin_host.enabled")
			require.NoDirExists(t, dataDir, "the refusal comes before any write")
		})
	}
}
