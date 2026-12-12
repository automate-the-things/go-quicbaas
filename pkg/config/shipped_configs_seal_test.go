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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestShippedConfigs_SecretsRequireSeal fails when a shipped configuration
// runs secrets without a seal: such a node would refuse every secret.
func TestShippedConfigs_SecretsRequireSeal(t *testing.T) {
	paths := []string{
		"../../.quicbaas.example.yaml",
		"../../configs/file-local.yaml",
		"../../configs/memory.yaml",
		"../../configs/pebble-local.yaml",
		"../../configs/raft-single-node.yaml",
		"../../configs/raft-3-node/node1.yaml",
		"../../configs/raft-3-node/node2.yaml",
		"../../configs/raft-3-node/node3.yaml",
	}
	for _, p := range paths {
		t.Run(p, func(t *testing.T) {
			cfg, err := LoadFromFile(p)
			require.NoError(t, err, "loading %s", p)
			if !cfg.Secrets.Enabled {
				return
			}
			assert.True(t, cfg.Seal.Enabled, "%s enables secrets without seal.enabled", p)
			assert.NotEqual(t, "none", cfg.Seal.Strategy, "%s enables secrets with seal.strategy none", p)
			assert.NotEmpty(t, cfg.Seal.Strategy, "%s enables secrets without a seal.strategy", p)
		})
	}
}
