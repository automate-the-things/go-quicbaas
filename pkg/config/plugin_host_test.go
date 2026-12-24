package config

import (
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginhost"
)

func TestPluginHost_OffByDefault(t *testing.T) {
	if Default().PluginHost.Enabled {
		t.Error("the plugin host is on in the default configuration")
	}
}

func TestLoader_PluginHostFromEnvironment(t *testing.T) {
	t.Setenv("QUICBAAS_PLUGIN_HOST_ENABLED", "true")
	cfg, err := NewLoader().Load(t.TempDir() + "/missing.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.PluginHost.Enabled {
		t.Error("QUICBAAS_PLUGIN_HOST_ENABLED=true did not reach plugin_host.enabled")
	}
}

// TestValidate_PluginHost: turning the host on is refused exactly in a build
// without it, and off is never refused.
func TestValidate_PluginHost(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		cfg := Default()
		cfg.PluginHost.Enabled = enabled
		refused := errors.Is(Validate(cfg), pluginhost.ErrNotBuilt)
		if want := enabled && !pluginhost.Compiled; refused != want {
			t.Errorf("enabled=%t in a build with the host=%t: refused=%t, want %t", enabled, pluginhost.Compiled, refused, want)
		}
	}
}
