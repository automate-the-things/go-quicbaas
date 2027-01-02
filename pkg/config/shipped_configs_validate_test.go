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
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const shippedConfigsDir = "../../configs"

// notServerConfigs names the files under configs/ that quicbaasd does not
// load, each with the reason. Every other file there is a server configuration.
var notServerConfigs = map[string]string{
	"README.md":                                   "documentation",
	"docker/docker-compose.file-local.yaml":       "Docker Compose file",
	"docker/docker-compose.memory.yaml":           "Docker Compose file",
	"docker/docker-compose.pebble-local.yaml":     "Docker Compose file",
	"docker/docker-compose.raft-3-node.yaml":      "Docker Compose file",
	"docker/docker-compose.raft-single-node.yaml": "Docker Compose file",
}

// shippedServerConfigs returns every server configuration under configs/,
// relative to that directory.
func shippedServerConfigs(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(shippedConfigsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(shippedConfigsDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if _, skip := notServerConfigs[rel]; !skip {
			files = append(files, rel)
		}
		return nil
	})
	require.NoError(t, err)
	require.Subset(t, files, []string{
		"file-local.yaml",
		"memory.yaml",
		"pebble-local.yaml",
		"raft-single-node.yaml",
		"raft-3-node/node1.yaml",
		"raft-3-node/node2.yaml",
		"raft-3-node/node3.yaml",
	}, "the shipped server configurations")
	return files
}

// TestShippedConfigs_PassTheValidator loads every server configuration under
// configs/ as the server does and runs the whole validator on it. Only the
// storage directories are replaced: the validator creates them and writes to
// them.
func TestShippedConfigs_PassTheValidator(t *testing.T) {
	for _, rel := range shippedServerConfigs(t) {
		t.Run(rel, func(t *testing.T) {
			cfg, err := LoadFromFile(filepath.Join(shippedConfigsDir, rel))
			require.NoError(t, err)

			dir := t.TempDir()
			if cfg.Storage.DataDir != "" {
				cfg.Storage.DataDir = filepath.Join(dir, "data")
			}
			if cfg.Storage.WALDir != "" {
				cfg.Storage.WALDir = filepath.Join(dir, "wal")
			}
			assert.NoError(t, Validate(cfg))
		})
	}
}

// TestShippedConfigs_SetOnlyKeysThatAreRead fails on a key that no field of
// Config takes. The loader ignores such a key, so it changes nothing.
func TestShippedConfigs_SetOnlyKeysThatAreRead(t *testing.T) {
	for _, rel := range shippedServerConfigs(t) {
		t.Run(rel, func(t *testing.T) {
			v := viper.New()
			v.SetConfigFile(filepath.Join(shippedConfigsDir, rel))
			require.NoError(t, v.ReadInConfig())
			assert.NoError(t, v.UnmarshalExact(Default()))
		})
	}
}

// TestShippedConfigs_RaftNodesFormOneCluster checks that the 3-node files
// describe one cluster: the same deployment and member list on every node, and
// an identity for each of the other members.
func TestShippedConfigs_RaftNodesFormOneCluster(t *testing.T) {
	nodes := make(map[uint64]*Config)
	var members []string
	for _, rel := range shippedServerConfigs(t) {
		if !strings.HasPrefix(rel, "raft-3-node/") {
			continue
		}
		cfg, err := LoadFromFile(filepath.Join(shippedConfigsDir, rel))
		require.NoError(t, err)
		require.NotContains(t, nodes, cfg.Raft.NodeID, "%s: raft.node_id is taken", rel)
		nodes[cfg.Raft.NodeID] = cfg
		members = append(members, fmt.Sprintf("%d=%s", cfg.Raft.NodeID, cfg.Raft.RaftAddress))
	}
	require.Len(t, nodes, 3)

	for id, cfg := range nodes {
		t.Run(fmt.Sprintf("node%d", id), func(t *testing.T) {
			assert.Equal(t, ServerModeCluster, cfg.Server.Mode)
			assert.ElementsMatch(t, members, cfg.Raft.JoinAddresses)
			assert.NotZero(t, cfg.Raft.DeploymentID)
			assert.Equal(t, nodes[1].Raft.DeploymentID, cfg.Raft.DeploymentID)

			var others, identified []string
			for other := range nodes {
				if other != id {
					others = append(others, strconv.FormatUint(other, 10))
				}
			}
			for _, entry := range cfg.Raft.MemberIdentities {
				member, identity, ok := strings.Cut(entry, "=")
				assert.True(t, ok && strings.HasPrefix(identity, "spki:"), "raft.member_identities entry %q", entry)
				identified = append(identified, member)
			}
			assert.ElementsMatch(t, others, identified)
		})
	}
}

// TestShippedConfigs_MemorySampleNamesNoDaemonCommand reads the header of
// memory.yaml. The daemon commands store in PebbleDB and the memory Compose
// file does not read the sample, so neither runs it in memory.
func TestShippedConfigs_MemorySampleNamesNoDaemonCommand(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(shippedConfigsDir, "memory.yaml"))
	require.NoError(t, err)
	header, _, found := strings.Cut(string(raw), "\nserver:")
	require.True(t, found, "memory.yaml has no server section")

	for _, command := range []string{"quicbaasd start", "quicbaasd node", "quicbaasd cluster", "docker compose"} {
		assert.NotContains(t, header, command)
	}
	assert.Contains(t, header, "a program that embeds the server")
}

// TestShippedConfigs_IdentityPlaceholderIsTheWholeValue checks that the files
// under configs/ name the placeholder of a Raft identity with its prefix:
// `qrdbd node-identity --cert` prints the prefix, so a step that replaces only
// the digest gives `spki:spki:...`.
func TestShippedConfigs_IdentityPlaceholderIsTheWholeValue(t *testing.T) {
	for _, rel := range []string{
		"README.md",
		"raft-3-node/node1.yaml",
		"raft-3-node/node2.yaml",
		"raft-3-node/node3.yaml",
	} {
		t.Run(rel, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(shippedConfigsDir, rel))
			require.NoError(t, err)
			text := string(raw)
			require.Contains(t, text, "spki:<sha256-hex>")
			assert.Equal(t, strings.Count(text, "spki:<sha256-hex>"), strings.Count(text, "<sha256-hex>"),
				"a placeholder without its spki: prefix")
		})
	}
}
