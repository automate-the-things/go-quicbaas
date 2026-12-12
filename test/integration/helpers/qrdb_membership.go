// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

//go:build integration

package helpers

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// memberView is one replica of a shard as go-qrdb's membership service
// reports it.
type memberView struct {
	ID       string
	Address  string
	IsLeader bool
}

// clusterView is a shard's members and leader. LeaderID is empty when the
// shard has no leader.
type clusterView struct {
	ShardID  uint64
	LeaderID string
	Members  []memberView
}

// errNoClusterManagement reports a client without a cluster management
// service.
var errNoClusterManagement = errors.New("the client has no cluster management service")

// errNoMembership reports a transport without go-qrdb's membership service.
var errNoMembership = errors.New("the transport has no cluster membership service")

// shardView reads the shard's members and leader through go-qrdb's
// membership service, which the SDK re-exports from ClusterMgmt().
// Errors wrap the cause, so an Unauthorized or Forbidden answer stays
// detectable.
func shardView(ctx context.Context, c quicbaas.Client, shardID uint64) (*clusterView, error) {
	mgmt := c.ClusterMgmt()
	if mgmt == nil {
		return nil, errNoClusterManagement
	}
	clients, err := mgmt.QRDBCluster()
	if err != nil {
		return nil, fmt.Errorf("cluster clients: %w", err)
	}
	if clients == nil || clients.Membership == nil {
		return nil, errNoMembership
	}

	members, err := clients.Membership.Members(ctx, shardID)
	if err != nil {
		return nil, fmt.Errorf("shard %d members: %w", shardID, err)
	}
	leaderID, hasLeader, err := clients.Membership.Leader(ctx, shardID)
	if err != nil {
		return nil, fmt.Errorf("shard %d leader: %w", shardID, err)
	}

	view := &clusterView{
		ShardID: shardID,
		Members: make([]memberView, 0, len(members)),
	}
	if hasLeader {
		view.LeaderID = strconv.FormatUint(leaderID, 10)
	}
	for _, member := range members {
		view.Members = append(view.Members, memberView{
			ID:       strconv.FormatUint(member.ReplicaID, 10),
			Address:  member.Address,
			IsLeader: hasLeader && member.ReplicaID == leaderID,
		})
	}
	return view, nil
}

// shardViews reads each of the shards through shardView, once per shard. It
// stops at the first error, so a node that cannot answer for every shard is
// treated as unavailable.
func shardViews(ctx context.Context, c quicbaas.Client, shardIDs []uint64) (map[uint64]*clusterView, error) {
	views := make(map[uint64]*clusterView, len(shardIDs))
	for _, shardID := range shardIDs {
		view, err := shardView(ctx, c, shardID)
		if err != nil {
			return nil, err
		}
		views[shardID] = view
	}
	return views, nil
}
