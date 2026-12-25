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

package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPluginHostEnabled_Layers resolves plugin_host.enabled the way quicbaasd
// does: off when nothing sets it, then the file, then the environment.
func TestPluginHostEnabled_Layers(t *testing.T) {
	const (
		env    = "QUICBAAS_PLUGIN_HOST_ENABLED"
		fileOn = "plugin_host:\n  enabled: true\n"
	)

	t.Run("unset is off", func(t *testing.T) {
		unsetEnv(t, env)
		require.False(t, resolveUpstreamConfig(t, "").PluginHost.Enabled)
	})
	t.Run("the file switches it on", func(t *testing.T) {
		unsetEnv(t, env)
		require.True(t, resolveUpstreamConfig(t, fileOn).PluginHost.Enabled)
	})
	t.Run("the environment beats the file", func(t *testing.T) {
		unsetEnv(t, env)
		t.Setenv(env, "false")
		require.False(t, resolveUpstreamConfig(t, fileOn).PluginHost.Enabled)
	})
}
