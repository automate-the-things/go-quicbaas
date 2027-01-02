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
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// checkShippedSeal returns an error when a node started with cfg would refuse
// every secret. secrets.enabled does not matter: the start of the secrets
// manager does not look at it.
func checkShippedSeal(cfg *Config) error {
	if !cfg.Seal.Enabled {
		return errors.New("seal.enabled is false")
	}
	if cfg.Seal.Strategy == "" || cfg.Seal.Strategy == "none" {
		return fmt.Errorf("seal.strategy is %q", cfg.Seal.Strategy)
	}
	return nil
}

// exampleServerConfigs returns every YAML file under examples/ that is a server
// configuration: all of them, except the workflow definitions and the
// config.yaml that an orchestration run.sh writes when it runs.
func exampleServerConfigs(t *testing.T) []string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir("../../examples", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if ext := filepath.Ext(path); ext != ".yaml" && ext != ".yml" {
			return nil
		}
		if strings.HasPrefix(entry.Name(), "workflow") {
			return nil
		}
		if ok, _ := filepath.Match("../../examples/orchestration/*/config.yaml", path); ok {
			return nil
		}
		paths = append(paths, path)
		return nil
	})
	require.NoError(t, err)
	return paths
}

// TestShippedConfigs_SecretsRequireSeal fails when a shipped configuration has
// no seal: such a node would refuse every secret.
func TestShippedConfigs_SecretsRequireSeal(t *testing.T) {
	paths := []string{"../../.quicbaas.example.yaml"}
	for _, pattern := range []string{"../../configs/*.yaml", "../../configs/raft-3-node/*.yaml"} {
		found, err := filepath.Glob(pattern)
		require.NoError(t, err)
		paths = append(paths, found...)
	}
	paths = append(paths, exampleServerConfigs(t)...)
	assert.Subset(t, paths, []string{
		"../../.quicbaas.example.yaml",
		"../../configs/file-local.yaml",
		"../../configs/memory.yaml",
		"../../configs/pebble-local.yaml",
		"../../configs/raft-single-node.yaml",
		"../../configs/raft-3-node/node1.yaml",
		"../../configs/raft-3-node/node2.yaml",
		"../../configs/raft-3-node/node3.yaml",
		"../../examples/cluster-multicast-psk.yaml",
	}, "the shipped configurations")

	for _, p := range paths {
		t.Run(p, func(t *testing.T) {
			cfg, err := LoadFromFile(p)
			require.NoError(t, err, "loading %s", p)
			assert.NoError(t, checkShippedSeal(cfg), "%s", p)
		})
	}
}

// TestShippedConfigCheck_RefusesAMissingSeal pins the check itself.
func TestShippedConfigCheck_RefusesAMissingSeal(t *testing.T) {
	tests := []struct {
		name     string
		secrets  bool
		enabled  bool
		strategy string
		wantErr  bool
	}{
		{name: "secrets off, seal off", strategy: "passphrase", wantErr: true},
		{name: "secrets on, seal off", secrets: true, strategy: "passphrase", wantErr: true},
		{name: "strategy none", secrets: true, enabled: true, strategy: "none", wantErr: true},
		{name: "empty strategy", secrets: true, enabled: true, wantErr: true},
		{name: "sealed", secrets: true, enabled: true, strategy: "passphrase"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &Config{}
			cfg.Secrets.Enabled = tt.secrets
			cfg.Seal.Enabled = tt.enabled
			cfg.Seal.Strategy = tt.strategy
			if tt.wantErr {
				assert.Error(t, checkShippedSeal(cfg))
				return
			}
			assert.NoError(t, checkShippedSeal(cfg))
		})
	}
}
