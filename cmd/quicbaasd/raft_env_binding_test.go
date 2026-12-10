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
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// sharedNodeConfig is the configuration file every node of a 3-node cluster
// shares. What differs per node (node ID, advertised Raft address, peers,
// founder identities, trust domain) arrives as environment overrides, the
// way test/integration/docker-compose.cluster.yml sets them per container.
const sharedNodeConfig = `logging:
  level: info
  format: json
server:
  mode: cluster
  host: 0.0.0.0
  shutdown_timeout: 30s
  rest:
    enabled: true
    port: 8080
  grpc:
    enabled: true
    port: 50051
  unix:
    enabled: true
    socket: /var/run/quicbaas/quicbaas.sock
  shards:
    - 1
security:
  tls_cert_file: /etc/quicbaas/server-tls/tls.crt
  tls_key_file: /etc/quicbaas/server-tls/tls.key
raft:
  deployment_id: 1
  mutual_tls: true
  tls_ca_file: /etc/quicbaas/raft-tls/ca.crt
  tls_cert_file: /etc/quicbaas/raft-node/tls.crt
  tls_key_file: /etc/quicbaas/raft-node/tls.key
  election_rtt: 10
  heartbeat_rtt: 1
  rtt_millisecond: 200
storage:
  backend: pebble
  data_dir: /data
seal:
  enabled: true
  strategy: passphrase
auth:
  enabled: true
`

// TestRaftNodeLoadsItsIdentityFromTheEnvironment starts the daemon's
// configuration path the way a cluster node starts: the shared configuration
// file plus the node's QUICBAAS_RAFT_* and QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN
// exports. Each export reaches the loaded configuration as Raft node 2.
func TestRaftNodeLoadsItsIdentityFromTheEnvironment(t *testing.T) {
	origCfg, origLog, origCfgFile := cfg, log, cfgFile
	t.Cleanup(func() {
		cfg, log, cfgFile = origCfg, origLog, origCfgFile
		raftAddress = ""
		viper.Reset()
	})
	for _, name := range raftEnv {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	for _, name := range []string{
		"QUICBAAS_SERVER_UNIX_SOCKET", "QUICBAAS_SERVER_UNIX_ENABLED",
		"QUICBAAS_RAFT_TLS_CERT_FILE", "QUICBAAS_RAFT_TLS_KEY_FILE", "QUICBAAS_RAFT_TLS_CA_FILE",
		"QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN",
	} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}

	const peer = ".cluster.example.test:63000"
	members := []string{"1=node1" + peer, "2=node2" + peer, "3=node3" + peer}
	t.Setenv("QUICBAAS_RAFT_NODE_ID", "2")
	t.Setenv("QUICBAAS_RAFT_RAFT_ADDRESS", "node2"+peer)
	t.Setenv("QUICBAAS_RAFT_LISTEN_HOST", "10.0.0.2")
	t.Setenv("QUICBAAS_RAFT_JOIN_ADDRESSES", strings.Join(members, ","))
	founders := []string{"1=spki:" + strings.Repeat("a1", 32), "3=spki:" + strings.Repeat("c3", 32)}
	t.Setenv("QUICBAAS_RAFT_MEMBER_IDENTITIES", strings.Join(founders, ","))
	t.Setenv("QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN", "quicbaas.example.test")

	cfgFile = filepath.Join(t.TempDir(), "quicbaas.yaml")
	require.NoError(t, os.WriteFile(cfgFile, []byte(sharedNodeConfig), 0o600))
	viper.Reset()
	initConfig()
	require.NoError(t, applyRaftFlags(newTestCmdWithRaftFlags(), failingHostname))

	assert.Equal(t, "cluster", cfg.Server.Mode)
	assert.EqualValues(t, 2, cfg.Raft.NodeID)
	assert.NotZero(t, cfg.Raft.DeploymentID, "every node must share one deployment ID")
	assert.Equal(t, "node2"+peer, cfg.Raft.RaftAddress)
	assert.Equal(t, "10.0.0.2", cfg.Raft.ListenHost)
	assert.ElementsMatch(t, members, cfg.Raft.JoinAddresses)
	// go-quicraft refuses to bootstrap unless every other founder is
	// identified; the daemon passes this list to go-qrdb unchanged.
	assert.Equal(t, founders, cfg.Raft.MemberIdentities)
	assert.True(t, cfg.Raft.MutualTLS)
	assert.Equal(t, "/etc/quicbaas/raft-tls/ca.crt", cfg.Raft.TLSCAFile)
	assert.Equal(t, "/etc/quicbaas/raft-node/tls.crt", cfg.Raft.TLSCertFile)
	assert.Equal(t, "/etc/quicbaas/raft-node/tls.key", cfg.Raft.TLSKeyFile)
	assert.Equal(t, "quicbaas.example.test", cfg.IAM.SPIFFETrustDomain, "first boot refuses an empty trust domain")
	assert.True(t, cfg.Seal.Enabled, "data must not rest unencrypted")
	assert.Equal(t, "/var/run/quicbaas/quicbaas.sock", cfg.Server.Unix.Socket)

	// The certificate files exist only on a node, so only the Raft and
	// server sections are held to validation here.
	var verrs config.ValidationErrors
	if err := config.Validate(cfg); err != nil && !errors.As(err, &verrs) {
		t.Fatalf("validate: %v", err)
	}
	for _, e := range verrs {
		if strings.HasPrefix(e.Field, "raft") || strings.HasPrefix(e.Field, "server") {
			t.Errorf("validate %s: %s", e.Field, e.Message)
		}
	}
}
