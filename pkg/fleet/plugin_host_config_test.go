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

package fleet

import (
	"strings"
	"testing"
)

func TestDecodeConfig_PluginHostEnabled(t *testing.T) {
	cfg := &Config{}
	if err := DecodeConfig([]byte("plugin_host:\n  enabled: true\n"), cfg); err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	if !cfg.PluginHost.Enabled {
		t.Fatal("plugin_host.enabled was not read")
	}
}

func TestDecodeConfig_PluginHostUnknownKeyRefused(t *testing.T) {
	err := DecodeConfig([]byte("plugin_host:\n  enable: true\n"), &Config{})
	if err == nil || !strings.Contains(err.Error(), "field enable not found") {
		t.Fatalf("DecodeConfig = %v; want the unknown key refused by name", err)
	}
}

// TestMarshalConfig_PluginHostOffIsNotWritten: an older agent refuses a key it
// does not know, so a config with the switch off does not carry it.
func TestMarshalConfig_PluginHostOffIsNotWritten(t *testing.T) {
	out, err := MarshalConfig(&Config{})
	if err != nil {
		t.Fatalf("MarshalConfig: %v", err)
	}
	if strings.Contains(string(out), "plugin_host") {
		t.Fatalf("config with the plugin host off carries plugin_host:\n%s", out)
	}
}
