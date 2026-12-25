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

// Package main: coverage for the agent-serve MCP preset resolver wiring.
package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
)

// baseACPConfig returns a minimal valid ACP-backend config with the on-disk
// mTLS material paths populated (as the deploy flow uploads them).
func baseACPConfig() *fleet.Config {
	return &fleet.Config{
		Backends:     []fleet.BackendKind{fleet.BackendACP},
		NodeCertFile: "/var/lib/quicbaas-agent/agent.crt",
		NodeKeyFile:  "/var/lib/quicbaas-agent/agent.key",
		ServerCAFile: "/var/lib/quicbaas-agent/server-ca.crt",
	}
}

// writeMCPTestPair writes a self-signed certificate for key with the given
// extended key usages, and key, to dir and returns their paths.
func writeMCPTestPair(t *testing.T, dir, name string, key *ecdsa.PrivateKey, usages ...x509.ExtKeyUsage) (string, string) {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  usages,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	certPath := filepath.Join(dir, name+".crt")
	keyPath := filepath.Join(dir, name+".key")
	require.NoError(t, os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600))
	return certPath, keyPath
}

func newMCPTestKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return key
}

// mcpNodeConfig returns a config with an MCP endpoint and the node's
// enrollment pair (client and server auth) on disk, and the node's key.
func mcpNodeConfig(t *testing.T) (*fleet.Config, *ecdsa.PrivateKey) {
	t.Helper()
	dir := t.TempDir()
	nodeKey := newMCPTestKey(t)
	cfg := baseACPConfig()
	cfg.MCPEndpoint = "https://cp.example.com:11443/mcp"
	cfg.NodeCertFile, cfg.NodeKeyFile = writeMCPTestPair(t, dir, "node", nodeKey,
		x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth)
	return cfg, nodeKey
}

// TestBuildAgentServeMCPResolver_NilWhenNoEndpoint verifies that no resolver is
// constructed when MCPEndpoint is empty — preserving current behavior (the
// "quicbaas" preset stays harmlessly unresolved).
func TestBuildAgentServeMCPResolver_NilWhenNoEndpoint(t *testing.T) {
	cfg := baseACPConfig()
	logger := newFleetServeLogger()

	assert.Nil(t, buildFleetServeMCPResolver(cfg, logger), "no endpoint -> nil resolver")

	cfg.MCPEndpoint = "   "
	assert.Nil(t, buildFleetServeMCPResolver(cfg, logger), "blank endpoint -> nil resolver")
}

// TestBuildAgentServeMCPResolver_WorkerCredentialIsItsOwn verifies the
// resolver hands spawned agents the workers' own client-only credential:
// the env names the worker files, and the key they hold is not the node's.
func TestBuildAgentServeMCPResolver_WorkerCredentialIsItsOwn(t *testing.T) {
	cfg, nodeKey := mcpNodeConfig(t)
	cfg.MCPCertFile, cfg.MCPKeyFile = writeMCPTestPair(t, t.TempDir(), "worker", newMCPTestKey(t), x509.ExtKeyUsageClientAuth)
	logger := newFleetServeLogger()

	resolver := buildFleetServeMCPResolver(cfg, logger)
	require.NotNil(t, resolver, "endpoint and worker credential set -> resolver wired")

	url, env, cleanup, err := resolver.Resolve(t.Context(), "sess", "acme")
	require.NoError(t, err)
	assert.Equal(t, cfg.MCPEndpoint, url)
	assert.Nil(t, cleanup)
	assert.Equal(t, cfg.MCPCertFile, env["QUICBAAS_MCP_CERT"])
	assert.Equal(t, cfg.MCPKeyFile, env["QUICBAAS_MCP_KEY"])
	assert.Equal(t, cfg.ServerCAFile, env["QUICBAAS_MCP_CA"])
	for _, path := range env {
		assert.NotEqual(t, cfg.NodeKeyFile, path, "a worker is handed the node's key file")
		assert.NotEqual(t, cfg.NodeCertFile, path, "a worker is handed the node's certificate")
	}

	pair, err := tls.LoadX509KeyPair(env["QUICBAAS_MCP_CERT"], env["QUICBAAS_MCP_KEY"])
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	require.NoError(t, err)
	assert.Equal(t, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, leaf.ExtKeyUsage)
	workerKey, ok := pair.PrivateKey.(interface{ Equal(crypto.PrivateKey) bool })
	require.True(t, ok)
	assert.False(t, workerKey.Equal(nodeKey), "the worker's TLS material holds the node's key")
}

// TestBuildAgentServeMCPResolver_NodeKeyNeverReachesAWorker verifies the
// resolver is not wired when the only credential on offer is the node's own
// key: unset, the node's enrollment pair, or a client-only certificate over
// the node's key.
func TestBuildAgentServeMCPResolver_NodeKeyNeverReachesAWorker(t *testing.T) {
	logger := newFleetServeLogger()

	cfg, _ := mcpNodeConfig(t)
	assert.Nil(t, buildFleetServeMCPResolver(cfg, logger), "no worker credential -> nil resolver")

	cfg, _ = mcpNodeConfig(t)
	cfg.MCPCertFile, cfg.MCPKeyFile = cfg.NodeCertFile, cfg.NodeKeyFile
	assert.Nil(t, buildFleetServeMCPResolver(cfg, logger), "the node's enrollment pair -> nil resolver")

	cfg, nodeKey := mcpNodeConfig(t)
	cfg.MCPCertFile, cfg.MCPKeyFile = writeMCPTestPair(t, t.TempDir(), "worker", nodeKey, x509.ExtKeyUsageClientAuth)
	assert.Nil(t, buildFleetServeMCPResolver(cfg, logger), "a client-only certificate over the node's key -> nil resolver")
}

// TestBuildAgentServeMCPResolver_ServerCapableCredentialRefused verifies a
// worker credential that may also serve TLS is refused.
func TestBuildAgentServeMCPResolver_ServerCapableCredentialRefused(t *testing.T) {
	logger := newFleetServeLogger()

	cfg, _ := mcpNodeConfig(t)
	cfg.MCPCertFile, cfg.MCPKeyFile = writeMCPTestPair(t, t.TempDir(), "worker", newMCPTestKey(t),
		x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth)
	assert.Nil(t, buildFleetServeMCPResolver(cfg, logger), "client and server auth -> nil resolver")

	cfg, _ = mcpNodeConfig(t)
	cfg.MCPCertFile, cfg.MCPKeyFile = writeMCPTestPair(t, t.TempDir(), "worker", newMCPTestKey(t))
	assert.Nil(t, buildFleetServeMCPResolver(cfg, logger), "no extended key usage -> nil resolver")
}

// TestBuildAgentServeMCPResolver_NilOnConstructionFailure verifies graceful
// degradation: when the endpoint is set but a required path is missing, the
// resolver is disabled (nil) rather than aborting the daemon.
func TestBuildAgentServeMCPResolver_NilOnConstructionFailure(t *testing.T) {
	cfg, _ := mcpNodeConfig(t)
	cfg.MCPCertFile, cfg.MCPKeyFile = writeMCPTestPair(t, t.TempDir(), "worker", newMCPTestKey(t), x509.ExtKeyUsageClientAuth)
	cfg.ServerCAFile = "" // force NewFileMCPPresetResolver to fail
	logger := newFleetServeLogger()

	assert.Nil(t, buildFleetServeMCPResolver(cfg, logger))
}

// TestBuildAgentBackends_BuildsWithMCPEndpoint verifies buildFleetBackends
// still constructs the ACP backends when an MCP endpoint is configured (the
// resolver is attached to each ACP backend's config).
func TestBuildAgentBackends_BuildsWithMCPEndpoint(t *testing.T) {
	cfg := baseACPConfig()
	cfg.MCPEndpoint = "https://cp.example.com:11443/mcp"
	logger := newFleetServeLogger()

	backends, err := buildFleetBackends(cfg, logger)
	require.NoError(t, err)
	assert.Contains(t, backends, "claude")
	assert.Contains(t, backends, "codex")
	assert.Contains(t, backends, "opencode")
}
