//go:build !integration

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

package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// noEffectCase sets one configuration key to a value other than its default.
type noEffectCase struct {
	key string
	set func(*config.Config)
}

// requireNoEffectKeysRefused proves for each case that a cluster node whose
// configuration sets the key does not start and that the error names that key
// alone, and that a standalone node, which has no Raft host, takes the same
// configuration.
func requireNoEffectKeysRefused(t *testing.T, cases []noEffectCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			cfg := clusterTestConfig()
			tc.set(cfg)

			qcfg, err := buildQRDBConfig(cfg, true)

			require.Nil(t, qcfg)
			var refused *NoEffectKeysError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, []string{tc.key}, refused.Keys)
			assert.ErrorContains(t, err, tc.key)
			assert.ErrorContains(t, err, "no effect")

			mustBuildQRDBConfig(t, cfg, false)
		})
	}
}

func TestBuildQRDBConfig_RaftKeysWithoutEffectAreRefused(t *testing.T) {
	requireNoEffectKeysRefused(t, []noEffectCase{
		{"raft.election_rtt", func(c *config.Config) { c.Raft.ElectionRTT = 30 }},
		{"raft.heartbeat_rtt", func(c *config.Config) { c.Raft.HeartbeatRTT = 3 }},
		{"raft.request_timeout", func(c *config.Config) { c.Raft.RequestTimeout = 3 * time.Second }},
		{"raft.rtt_millisecond", func(c *config.Config) { c.Raft.RTTMillisecond = 100 }},
		{"raft.mutual_tls", func(c *config.Config) { c.Raft.MutualTLS = false }},
		{"raft.max_send_queue_size", func(c *config.Config) { c.Raft.MaxSendQueueSize = 512 }},
		{"raft.max_receive_queue_size", func(c *config.Config) { c.Raft.MaxReceiveQueueSize = 512 }},
		{"raft.max_snapshot_send_bps", func(c *config.Config) { c.Raft.MaxSnapshotSendBPS = 1 << 20 }},
		{"raft.max_snapshot_recv_bps", func(c *config.Config) { c.Raft.MaxSnapshotRecvBPS = 1 << 20 }},
		{"raft.notify_commit", func(c *config.Config) { c.Raft.NotifyCommit = false }},
		{"raft.enable_metrics", func(c *config.Config) { c.Raft.EnableMetrics = false }},
		{"raft.write_mode", func(c *config.Config) { c.Raft.WriteMode = "wal" }},
		{"raft.batch_max_size", func(c *config.Config) { c.Raft.BatchMaxSize = 100 }},
		{"raft.batch_flush_interval", func(c *config.Config) { c.Raft.BatchFlushInterval = 5 * time.Millisecond }},
		{"raft.bootstrap_timeout", func(c *config.Config) { c.Raft.BootstrapTimeout = time.Minute }},
		{"raft.leader_wait_timeout", func(c *config.Config) { c.Raft.LeaderWaitTimeout = time.Minute }},
		{"raft.join_timeout", func(c *config.Config) { c.Raft.JoinTimeout = time.Minute }},
		{"raft.min_nodes", func(c *config.Config) { c.Raft.MinNodes = 3 }},
	})
}

func TestBuildQRDBConfig_DiscoveryKeysWithoutEffectAreRefused(t *testing.T) {
	requireNoEffectKeysRefused(t, []noEffectCase{
		{"discovery.namespace", func(c *config.Config) { c.Discovery.Namespace = "quicbaas" }},
		{"discovery.label_selector", func(c *config.Config) { c.Discovery.LabelSelector = "app=quicbaas" }},
		{"discovery.update_interval", func(c *config.Config) { c.Discovery.UpdateInterval = time.Minute }},
		{"discovery.kube_config", func(c *config.Config) { c.Discovery.KubeConfig = "/etc/quicbaas/kubeconfig" }},
		{"discovery.consul_token", func(c *config.Config) { c.Discovery.ConsulToken = "example" }},
		{"discovery.multicast.group", func(c *config.Config) { c.Discovery.Multicast.Group = "239.255.77.78" }},
		{"discovery.multicast.port", func(c *config.Config) { c.Discovery.Multicast.Port = 63778 }},
		{"discovery.multicast.interface", func(c *config.Config) { c.Discovery.Multicast.Interface = "eth0" }},
		{"discovery.multicast.broadcast_interval", func(c *config.Config) { c.Discovery.Multicast.BroadcastInterval = time.Second }},
		{"discovery.multicast.peer_ttl", func(c *config.Config) { c.Discovery.Multicast.PeerTTL = time.Minute }},
		{"discovery.dns_interval", func(c *config.Config) { c.Discovery.DNSInterval = time.Minute }},
	})
}

// TestBuildQRDBConfig_DocumentedMulticastDefaultsAreAccepted proves that a
// configuration that spells out the documented multicast defaults, which the
// loaded defaults leave unset, builds a cluster node configuration.
func TestBuildQRDBConfig_DocumentedMulticastDefaultsAreAccepted(t *testing.T) {
	cfg := clusterTestConfig()
	cfg.Discovery.Multicast.Group = "239.255.77.77"
	cfg.Discovery.Multicast.Port = 63777
	cfg.Discovery.Multicast.BroadcastInterval = 2 * time.Second
	cfg.Discovery.Multicast.PeerTTL = 10 * time.Second

	mustBuildQRDBConfig(t, cfg, true)
}

// TestBuildQRDBConfig_NoEffectKeysAreNamedTogether proves that one failed
// start names every such key, so the operator removes them in one edit.
func TestBuildQRDBConfig_NoEffectKeysAreNamedTogether(t *testing.T) {
	cfg := clusterTestConfig()
	cfg.Raft.ElectionRTT = 30
	cfg.Raft.MinNodes = 3

	_, err := buildQRDBConfig(cfg, true)

	var refused *NoEffectKeysError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, []string{"raft.election_rtt", "raft.min_nodes"}, refused.Keys)
}

// TestBuildQRDBConfig_DefaultsAndBootstrapSwitchAreAccepted proves that the
// shipped defaults, unset keys, and either value of raft.enable_bootstrap
// build a cluster node configuration.
func TestBuildQRDBConfig_DefaultsAndBootstrapSwitchAreAccepted(t *testing.T) {
	for _, enable := range []bool{true, false} {
		cfg := config.DefaultConfig()
		cfg.Storage.DataDir = t.TempDir()
		cfg.Raft.EnableBootstrap = enable
		mustBuildQRDBConfig(t, cfg, true)

		cfg.Raft.ElectionRTT, cfg.Raft.HeartbeatRTT, cfg.Raft.RTTMillisecond, cfg.Raft.RequestTimeout = 0, 0, 0, 0
		cfg.Raft.MaxSendQueueSize, cfg.Raft.MaxReceiveQueueSize = 0, 0
		mustBuildQRDBConfig(t, cfg, true)
	}
}

// TestShippedClusterConfigurationsStartACluster proves that no configuration
// file in the repository that starts a cluster node sets a refused key.
func TestShippedClusterConfigurationsStartACluster(t *testing.T) {
	for _, path := range []string{
		"../../.quicbaas.example.yaml",
		"../../configs/raft-single-node.yaml",
		"../../configs/raft-3-node/node1.yaml",
		"../../configs/raft-3-node/node2.yaml",
		"../../configs/raft-3-node/node3.yaml",
		"../../examples/cluster-multicast-psk.yaml",
		"../../test/integration/quicbaas.yaml",
		"../../test/integration/quicbaas-cluster.yaml",
	} {
		t.Run(path, func(t *testing.T) {
			require.FileExists(t, path)
			cfg, err := config.LoadFromFile(path)
			require.NoError(t, err)
			require.NoError(t, checkNoEffectKeys(cfg))
		})
	}
}
