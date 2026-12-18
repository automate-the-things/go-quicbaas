//go:build raft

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

package devcluster

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/internal/seedguard"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

func seedTestPin(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// TestGenerateConfigFiles_KeepsBootstrapBlock proves a node started from a
// generated config file meets the same seed refusal as one started from the
// node configuration in memory (#3748): the generated YAML carries the
// bootstrap block the manager cloned from the base configuration.
func TestGenerateConfigFiles_KeepsBootstrapBlock(t *testing.T) {
	str := func(s string) *string { return &s }
	pin := seedTestPin(t)
	tests := []struct {
		name      string
		bootstrap config.BootstrapConfig
		want      error
		refused   bool // generation itself refuses the pin
	}{
		{name: "seed and pin", bootstrap: config.BootstrapConfig{Seed: str("/etc/quicbaas/seed.json"), SeedTrust: str(pin)}, want: seedguard.ErrSeedNotApplied},
		{name: "seed without pin", bootstrap: config.BootstrapConfig{Seed: str("/etc/quicbaas/seed.json")}, want: seedguard.ErrSeedWithoutTrust},
		{name: "empty seed", bootstrap: config.BootstrapConfig{Seed: str(""), SeedTrust: str(pin)}, want: seedguard.ErrSeedBlank},
		{name: "blank pin", bootstrap: config.BootstrapConfig{SeedTrust: str("  \n")}, want: seedguard.ErrSeedTrustNotPublicKey, refused: true},
		{name: "no block", bootstrap: config.BootstrapConfig{}, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := createTestBaseConfig()
			base.Bootstrap = tt.bootstrap
			log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
			require.NoError(t, err)
			dataDir := t.TempDir()
			mgr, err := NewManager(&ManagerConfig{
				DevCluster: &config.DevClusterConfig{
					NodeCount:         3,
					DataDir:           dataDir,
					BasePorts:         config.DefaultDevClusterPorts(),
					UnixSocketPattern: filepath.Join(dataDir, "quicbaas-node-{n}.sock"),
				},
				BaseConfig: base,
				Logger:     log,
			})
			require.NoError(t, err)
			require.NoError(t, mgr.Start(context.Background()))

			outputDir := t.TempDir()
			err = NewConfigGenerator(mgr).GenerateConfigFiles(outputDir)
			if tt.refused {
				require.ErrorIs(t, err, tt.want)
				entries, err := os.ReadDir(outputDir)
				require.NoError(t, err)
				require.Empty(t, entries, "no node file is written")
				return
			}
			require.NoError(t, err)

			for _, node := range mgr.Nodes() {
				inMemory := seedguard.CheckStartup(node.Config.Bootstrap.Seed, node.Config.Bootstrap.SeedTrust)
				if tt.want == nil {
					require.NoError(t, inMemory)
				} else {
					require.ErrorIs(t, inMemory, tt.want)
				}

				loaded, err := config.NewLoader().Load(filepath.Join(outputDir, fmt.Sprintf("node-%d.yaml", node.NodeID)))
				require.NoError(t, err)
				require.Equal(t, node.Config.Bootstrap, loaded.Bootstrap, "node %d's file keeps the block", node.NodeID)
				fromFile := seedguard.CheckStartup(loaded.Bootstrap.Seed, loaded.Bootstrap.SeedTrust)
				if tt.want == nil {
					require.NoError(t, fromFile)
				} else {
					require.ErrorIs(t, fromFile, tt.want, "node %d's file is refused as in memory", node.NodeID)
				}
			}
		})
	}
}

// TestGenerateConfigFiles_RefusesPrivateKeyPin proves a private key supplied
// as the pin by mistake is refused before generation writes anything
// (#3752): no node file, nor the output directory, holds a copy of it.
func TestGenerateConfigFiles_RefusesPrivateKeyPin(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	private := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))

	base := createTestBaseConfig()
	base.Bootstrap = config.BootstrapConfig{SeedTrust: &private}
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	dataDir := t.TempDir()
	mgr, err := NewManager(&ManagerConfig{
		DevCluster: &config.DevClusterConfig{
			NodeCount:         3,
			DataDir:           dataDir,
			BasePorts:         config.DefaultDevClusterPorts(),
			UnixSocketPattern: filepath.Join(dataDir, "quicbaas-node-{n}.sock"),
		},
		BaseConfig: base,
		Logger:     log,
	})
	require.NoError(t, err)
	require.NoError(t, mgr.Start(context.Background()))

	outputDir := filepath.Join(t.TempDir(), "nodes")
	err = NewConfigGenerator(mgr).GenerateConfigFiles(outputDir)
	require.ErrorIs(t, err, seedguard.ErrSeedTrustNotPublicKey)
	_, statErr := os.Stat(outputDir)
	require.True(t, os.IsNotExist(statErr), "no output directory is created")
}


// TestGenerateConfigFiles_NodeWithoutConfig proves generation still writes
// the file of a node whose Config a caller cleared through the manager's
// node pointers (#3753): the pin check skips it, and the file comes from the
// node's ports, address and data directory.
func TestGenerateConfigFiles_NodeWithoutConfig(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	dataDir := t.TempDir()
	mgr, err := NewManager(&ManagerConfig{
		DevCluster: &config.DevClusterConfig{
			NodeCount:         3,
			DataDir:           dataDir,
			BasePorts:         config.DefaultDevClusterPorts(),
			UnixSocketPattern: filepath.Join(dataDir, "quicbaas-node-{n}.sock"),
		},
		BaseConfig: createTestBaseConfig(),
		Logger:     log,
	})
	require.NoError(t, err)
	require.NoError(t, mgr.Start(context.Background()))
	node := mgr.Nodes()[0]
	node.Config = nil

	outputDir := filepath.Join(t.TempDir(), "nodes")
	require.NotPanics(t, func() {
		err = NewConfigGenerator(mgr).GenerateConfigFiles(outputDir)
	})
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(outputDir, fmt.Sprintf("node-%d.yaml", node.NodeID)))
	require.NoError(t, err, "the node's file is written")
}
