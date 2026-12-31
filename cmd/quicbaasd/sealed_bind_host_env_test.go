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

// TestInitConfig_SealedBindHostEnv resolves the sealed listeners' address as
// quicbaasd does. The environment sets it even when the config file does not
// name the key: a container publishes the sealed listeners that way, and a
// node that stayed on loopback could not be unsealed from outside it.
func TestInitConfig_SealedBindHostEnv(t *testing.T) {
	const env = "QUICBAAS_SERVER_SEALED_BIND_HOST"
	const withoutKey = "server:\n  host: 192.0.2.10\n"
	const withKey = "server:\n  sealed_bind_host: 192.0.2.11\n"

	for _, tc := range []struct {
		name     string
		fileYAML string
		env      string
		want     string
	}{
		{name: "neither set stays on loopback", fileYAML: withoutKey, want: config.DefaultSealedBindHost},
		{name: "file", fileYAML: withKey, want: "192.0.2.11"},
		{name: "env, key not in the file", fileYAML: withoutKey, env: "0.0.0.0", want: "0.0.0.0"},
		{name: "env over file", fileYAML: withKey, env: "0.0.0.0", want: "0.0.0.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			unsetEnv(t, env)
			if tc.env != "" {
				t.Setenv(env, tc.env)
			}
			got := resolveUpstreamConfig(t, tc.fileYAML)
			assert.Equal(t, tc.want, got.Server.ResolveSealedBindHost())
		})
	}
}
