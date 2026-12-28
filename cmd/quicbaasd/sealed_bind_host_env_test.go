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
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

const sealedBindHostEnv = "QUICBAAS_SERVER_SEALED_BIND_HOST"

// TestInitConfig_SealedBindHostFromEnv proves the daemon's own config path
// (initConfig, used by `quicbaasd start`) reads server.sealed_bind_host from
// the environment when the config file does not name it, as the Loader does.
// Without it a node told to open its sealed window to remote officers keeps
// listening on loopback only.
func TestInitConfig_SealedBindHostFromEnv(t *testing.T) {
	t.Setenv(sealedBindHostEnv, "0.0.0.0")

	got := resolveUpstreamConfig(t, "")

	assert.Equal(t, "0.0.0.0", got.Server.SealedBindHost)
	assert.Equal(t, "0.0.0.0", got.Server.ResolveSealedBindHost())
}

// TestInitConfig_SealedBindHostEnvOverridesFile pins the precedence: the
// environment wins over the file, as for every other bound key.
func TestInitConfig_SealedBindHostEnvOverridesFile(t *testing.T) {
	t.Setenv(sealedBindHostEnv, "0.0.0.0")

	got := resolveUpstreamConfig(t, "server:\n  sealed_bind_host: \"127.0.0.2\"\n")

	assert.Equal(t, "0.0.0.0", got.Server.ResolveSealedBindHost())
}

// TestInitConfig_SealedBindHostDefaultsToLoopback pins that with neither the
// environment nor the file naming it, the sealed window stays on loopback.
func TestInitConfig_SealedBindHostDefaultsToLoopback(t *testing.T) {
	unsetEnv(t, sealedBindHostEnv)

	got := resolveUpstreamConfig(t, "")

	assert.Equal(t, config.DefaultSealedBindHost, got.Server.ResolveSealedBindHost())
}

// TestInitConfig_SealedBindHostFromFile pins that a file value is used when
// the environment is silent.
func TestInitConfig_SealedBindHostFromFile(t *testing.T) {
	unsetEnv(t, sealedBindHostEnv)

	got := resolveUpstreamConfig(t, "server:\n  sealed_bind_host: \"127.0.0.2\"\n")

	assert.Equal(t, "127.0.0.2", got.Server.ResolveSealedBindHost())
}
