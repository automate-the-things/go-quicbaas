//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginhost"
)

func TestResolveServeConfig_PluginHost(t *testing.T) {
	const on = "plugin_host:\n  enabled: true\n"
	cases := []struct {
		name string
		body string
		args []string
		want bool
	}{
		{name: "off by default"},
		{name: "flag", args: []string{"--plugin-host"}, want: true},
		{name: "file", body: on, want: true},
		{name: "flag overrides file", body: on, args: []string{"--plugin-host=false"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"--config", writeServeConfig(t, serveConfigBody+tc.body)}, tc.args...)
			cfg, err := resolveServeConfig(parsedServeCommand(t, args...).Flags())
			if err != nil {
				t.Fatalf("resolveServeConfig: %v", err)
			}
			if cfg.PluginHost.Enabled != tc.want {
				t.Errorf("plugin host enabled = %t, want %t", cfg.PluginHost.Enabled, tc.want)
			}
		})
	}
}

// TestRunFleetServe_PluginHost: the agent with the host turned on refuses to
// start in a build without it, before it touches its work directory, and goes
// on to the work directory in a build with it.
func TestRunFleetServe_PluginHost(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	cmd := serveWorkDirCommand(t, filepath.Join(file, "work"))
	if err := cmd.Flags().Set("plugin-host", "true"); err != nil {
		t.Fatalf("set --plugin-host: %v", err)
	}

	err := runFleetServe(cmd, nil)
	if !pluginhost.Compiled {
		if !errors.Is(err, pluginhost.ErrNotBuilt) {
			t.Fatalf("err = %v, want ErrNotBuilt", err)
		}
		return
	}
	var opErr *fleet.OpError
	if !errors.As(err, &opErr) {
		t.Fatalf("err = %v, want the work directory's *fleet.OpError", err)
	}
}
