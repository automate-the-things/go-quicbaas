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

package service

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/shards"
)

// TestClusterMembers_ReadsPlatformShardPeers proves the members come from the
// platform shard's entry of go-qrdb's Peers answer, not another shard's.
func TestClusterMembers_ReadsPlatformShardPeers(t *testing.T) {
	mt := &svcBoostMockTransport{peersResult: &transport.PeersResponse{Shards: []transport.ShardPeers{
		{ShardID: shards.PlatformShardID + 1, Peers: []transport.PeerInfo{{ReplicaID: 9, Address: "192.0.2.9:7000"}}},
		{ShardID: shards.PlatformShardID, Peers: []transport.PeerInfo{
			{ReplicaID: 1, Address: "192.0.2.1:7000", IsLeader: true},
			{ReplicaID: 2, Address: "192.0.2.2:7000"},
			{ReplicaID: 3, Address: "192.0.2.3:7000"},
		}},
	}}}
	svc := &quicBaaS{qrdbClient: newSvcBoostMockQRDBProviderFull(mt)}

	members, err := svc.ClusterMembers(context.Background())
	require.NoError(t, err)
	assert.Equal(t, map[uint64]string{1: "192.0.2.1:7000", 2: "192.0.2.2:7000", 3: "192.0.2.3:7000"}, members)
}

// TestClusterMembers_NoQRDBClient is a cluster of one: no members, no error.
func TestClusterMembers_NoQRDBClient(t *testing.T) {
	members, err := (&quicBaaS{}).ClusterMembers(context.Background())
	require.NoError(t, err)
	assert.Nil(t, members)
}

// TestClusterMembers_PeersError wraps the Peers failure with its cause.
func TestClusterMembers_PeersError(t *testing.T) {
	cause := stderrors.New("peers unavailable")
	svc := &quicBaaS{qrdbClient: newSvcBoostMockQRDBProviderFull(&svcBoostMockTransport{peersErr: cause})}

	members, err := svc.ClusterMembers(context.Background())
	require.ErrorIs(t, err, cause)
	assert.Nil(t, members)
}

// TestClusterMembers_PlatformShardMissing refuses a Peers answer without the
// platform shard rather than reporting an empty cluster.
func TestClusterMembers_PlatformShardMissing(t *testing.T) {
	mt := &svcBoostMockTransport{peersResult: &transport.PeersResponse{Shards: []transport.ShardPeers{
		{ShardID: shards.PlatformShardID + 1, Peers: []transport.PeerInfo{{ReplicaID: 9}}},
	}}}
	svc := &quicBaaS{qrdbClient: newSvcBoostMockQRDBProviderFull(mt)}

	members, err := svc.ClusterMembers(context.Background())
	var notIn *PlatformShardNotInPeersError
	require.ErrorAs(t, err, &notIn)
	assert.Nil(t, members)
}
