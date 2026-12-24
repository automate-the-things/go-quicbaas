package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginhost"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
)

// TestBindEnvVars_BindsPluginHost: the daemon's own viper, not only
// pkg/config's loader, reads QUICBAAS_PLUGIN_HOST_ENABLED.
func TestBindEnvVars_BindsPluginHost(t *testing.T) {
	viper.Reset()
	defer viper.Reset()
	viper.SetEnvPrefix("QUICBAAS")
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	bindEnvVars()

	t.Setenv("QUICBAAS_PLUGIN_HOST_ENABLED", "true")
	require.True(t, viper.GetBool("plugin_host.enabled"))
}

// TestRunDaemon_PluginHost: with the host turned on, a build without it never
// builds the server, and a build with it goes on to the server.
func TestRunDaemon_PluginHost(t *testing.T) {
	log = createTestLogger(t)

	cfg = config.Default()
	cfg.Storage.DataDir = t.TempDir()
	cfg.Storage.WALDir = filepath.Join(cfg.Storage.DataDir, "wal")
	cfg.Server.Unix.Enabled = false
	cfg.PluginHost.Enabled = true

	built := false
	orig := newDaemonServer
	t.Cleanup(func() { newDaemonServer = orig })
	newDaemonServer = func(*config.Config, ...server.ServerOption) (*server.Server, error) {
		built = true
		return nil, errStopBeforeServe
	}

	err := runDaemon("test-plugin-host")
	if pluginhost.Compiled {
		require.ErrorIs(t, err, errStopBeforeServe)
		require.True(t, built)
		return
	}
	require.ErrorIs(t, err, pluginhost.ErrNotBuilt)
	require.False(t, built, "the server was built although the host was refused")
}
