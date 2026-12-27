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
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// clearQuicbaasEnv removes every QUICBAAS_ variable for the length of the
// test: the loader reads them over the file.
func clearQuicbaasEnv(t *testing.T) {
	t.Helper()
	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, "QUICBAAS_") {
			continue
		}
		t.Setenv(name, value) // registers the restore
		require.NoError(t, os.Unsetenv(name))
	}
}

// loadShippedConfig loads a file of the repository, named relative to its
// root. The storage directories move under a temporary directory: the paths in
// the file are the operator's, and Validate creates them.
func loadShippedConfig(t *testing.T, rel string) *Config {
	t.Helper()
	clearQuicbaasEnv(t)
	cfg, err := LoadFromFile(filepath.Join(repoRoot(t), filepath.FromSlash(rel)))
	require.NoError(t, err, "loading %s", rel)
	if cfg.Storage.Backend != StorageBackendMemory {
		dir := t.TempDir()
		cfg.Storage.DataDir = filepath.Join(dir, "data")
		cfg.Storage.WALDir = filepath.Join(dir, "wal")
	}
	return cfg
}

// sampleConfigs returns every sample configuration under configs/, relative to
// the repository root. configs/docker holds Compose files, not configurations.
func sampleConfigs(t *testing.T) []string {
	t.Helper()
	root := repoRoot(t)
	var found []string
	err := filepath.WalkDir(filepath.Join(root, "configs"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "configs/docker" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(rel) == ".yaml" {
			found = append(found, rel)
		}
		return nil
	})
	require.NoError(t, err)
	return found
}

// configSections returns the mapstructure names of the fields of Config.
func configSections() map[string]bool {
	typ := reflect.TypeOf(Config{})
	names := make(map[string]bool, typ.NumField())
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("mapstructure"), ",")
		if name != "" && name != "-" {
			names[name] = true
		}
	}
	return names
}

// TestShippedConfigs_LoadAndValidate fails when a sample configuration does
// not load, when the validator refuses it, or when it has a top-level section
// the loader would ignore.
func TestShippedConfigs_LoadAndValidate(t *testing.T) {
	files := sampleConfigs(t)
	require.Subset(t, files, []string{
		"configs/memory.yaml",
		"configs/file-local.yaml",
		"configs/pebble-local.yaml",
		"configs/raft-single-node.yaml",
		"configs/raft-3-node/node1.yaml",
		"configs/raft-3-node/node2.yaml",
		"configs/raft-3-node/node3.yaml",
	}, "the sample configurations")
	sections := configSections()

	for _, rel := range files {
		t.Run(rel, func(t *testing.T) {
			assert.NoError(t, Validate(loadShippedConfig(t, rel)), "validating %s", rel)

			data, err := os.ReadFile(filepath.Join(repoRoot(t), filepath.FromSlash(rel)))
			require.NoError(t, err)
			var keys map[string]any
			require.NoError(t, yaml.Unmarshal(data, &keys))
			require.NotEmpty(t, keys)
			for key := range keys {
				assert.True(t, sections[key], "%s: the top-level key %q is not a section of the configuration", rel, key)
			}
		})
	}
}

// TestShippedConfigs_ClusterSamples checks that the Raft samples select the
// cluster mode, and that the 3-node files describe one cluster.
func TestShippedConfigs_ClusterSamples(t *testing.T) {
	t.Run("raft-single-node", func(t *testing.T) {
		cfg := loadShippedConfig(t, "configs/raft-single-node.yaml")
		assert.Equal(t, ServerModeCluster, cfg.Server.Mode)
	})

	var members []string
	for id := uint64(1); id <= 3; id++ {
		rel := fmt.Sprintf("configs/raft-3-node/node%d.yaml", id)
		cfg := loadShippedConfig(t, rel)
		assert.Equal(t, ServerModeCluster, cfg.Server.Mode, "%s: server.mode", rel)
		assert.EqualValues(t, id, cfg.Raft.NodeID, "%s: raft.node_id", rel)
		assert.Len(t, cfg.Raft.JoinAddresses, 3, "%s: raft.join_addresses", rel)
		assert.Contains(t, cfg.Raft.JoinAddresses,
			fmt.Sprintf("%d=%s", cfg.Raft.NodeID, cfg.Raft.RaftAddress),
			"%s: raft.join_addresses names the node itself", rel)
		if id == 1 {
			members = cfg.Raft.JoinAddresses
			continue
		}
		assert.Equal(t, members, cfg.Raft.JoinAddresses, "%s: the same members as node1", rel)
	}
}

// TestShippedConfigs_ExampleIsStillRefused records a known refusal: the
// annotated example lists the tofu strategy, which needs a pin store. When the
// file is corrected, delete this test and add the file to
// TestShippedConfigs_LoadAndValidate.
func TestShippedConfigs_ExampleIsStillRefused(t *testing.T) {
	err := Validate(loadShippedConfig(t, ".quicbaas.example.yaml"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "trust")
}
