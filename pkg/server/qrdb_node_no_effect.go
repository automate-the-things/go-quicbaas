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
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// The documented multicast defaults. The loaded default configuration leaves
// these keys unset, so a file that spells one out is not at the loaded default.
const (
	defaultMulticastGroup             = "239.255.77.77"
	defaultMulticastPort              = 63777
	defaultMulticastBroadcastInterval = 2 * time.Second
	defaultMulticastPeerTTL           = 10 * time.Second
)

// NoEffectKeysError reports cluster configuration keys that are set although
// the embedded node has no setting they could reach.
type NoEffectKeysError struct {
	// Keys lists the configuration keys, in the order of the configuration.
	Keys []string
}

// Error implements error.
func (e *NoEffectKeysError) Error() string {
	return "configuration keys that have no effect on a cluster node are set, remove them: " + strings.Join(e.Keys, ", ")
}

// keyUse is one configuration key and whether it is set to something other
// than its default.
type keyUse struct {
	key string
	set bool
}

// changed reports whether v is neither unset nor the default def.
func changed[T comparable](v, def T) bool {
	var unset T
	return v != unset && v != def
}

// checkNoEffectKeys returns a *NoEffectKeysError naming every key of cfg that
// the embedded node cannot honour and that is not at its default.
func checkNoEffectKeys(cfg *config.Config) error {
	var keys []string
	for _, k := range append(noEffectRaftKeys(&cfg.Raft), noEffectDiscoveryKeys(&cfg.Discovery)...) {
		if k.set {
			keys = append(keys, k.key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return &NoEffectKeysError{Keys: keys}
}

// noEffectRaftKeys lists the raft keys the embedded node has no setting for.
// A switch has no unset value, so any value but its default counts as set.
func noEffectRaftKeys(c *config.RaftConfig) []keyUse {
	def := config.DefaultRaftConfig()
	return []keyUse{
		{"raft.election_rtt", changed(c.ElectionRTT, def.ElectionRTT)},
		{"raft.heartbeat_rtt", changed(c.HeartbeatRTT, def.HeartbeatRTT)},
		{"raft.request_timeout", changed(c.RequestTimeout, def.RequestTimeout)},
		{"raft.rtt_millisecond", changed(c.RTTMillisecond, def.RTTMillisecond)},
		{"raft.mutual_tls", c.MutualTLS != def.MutualTLS},
		{"raft.max_send_queue_size", changed(c.MaxSendQueueSize, def.MaxSendQueueSize)},
		{"raft.max_receive_queue_size", changed(c.MaxReceiveQueueSize, def.MaxReceiveQueueSize)},
		{"raft.max_snapshot_send_bps", changed(c.MaxSnapshotSendBPS, def.MaxSnapshotSendBPS)},
		{"raft.max_snapshot_recv_bps", changed(c.MaxSnapshotRecvBPS, def.MaxSnapshotRecvBPS)},
		{"raft.notify_commit", c.NotifyCommit != def.NotifyCommit},
		{"raft.enable_metrics", c.EnableMetrics != def.EnableMetrics},
		{"raft.write_mode", changed(c.WriteMode, def.WriteMode)},
		{"raft.batch_max_size", changed(c.BatchMaxSize, def.BatchMaxSize)},
		{"raft.batch_flush_interval", changed(c.BatchFlushInterval, def.BatchFlushInterval)},
		{"raft.bootstrap_timeout", changed(c.BootstrapTimeout, def.BootstrapTimeout)},
		{"raft.leader_wait_timeout", changed(c.LeaderWaitTimeout, def.LeaderWaitTimeout)},
		{"raft.join_timeout", changed(c.JoinTimeout, def.JoinTimeout)},
		{"raft.min_nodes", changed(c.MinNodes, def.MinNodes)},
	}
}

// noEffectDiscoveryKeys lists the discovery keys nothing reads. The embedded
// node takes its members from raft.join_addresses and runs no discovery of its
// own, so neither the multicast address nor the token of a discovery service
// reaches anything.
func noEffectDiscoveryKeys(c *config.DiscoveryConfig) []keyUse {
	def := config.DefaultDiscoveryConfig()
	m := &c.Multicast
	return []keyUse{
		{"discovery.namespace", changed(c.Namespace, def.Namespace)},
		{"discovery.label_selector", changed(c.LabelSelector, def.LabelSelector)},
		{"discovery.update_interval", changed(c.UpdateInterval, def.UpdateInterval)},
		{"discovery.kube_config", changed(c.KubeConfig, def.KubeConfig)},
		{"discovery.consul_token", changed(c.ConsulToken, def.ConsulToken)},
		{"discovery.multicast.group", changed(m.Group, defaultMulticastGroup)},
		{"discovery.multicast.port", changed(m.Port, defaultMulticastPort)},
		{"discovery.multicast.interface", changed(m.Interface, def.Multicast.Interface)},
		{"discovery.multicast.broadcast_interval", changed(m.BroadcastInterval, defaultMulticastBroadcastInterval)},
		{"discovery.multicast.peer_ttl", changed(m.PeerTTL, defaultMulticastPeerTTL)},
		{"discovery.dns_interval", changed(c.DNSInterval, def.DNSInterval)},
	}
}
