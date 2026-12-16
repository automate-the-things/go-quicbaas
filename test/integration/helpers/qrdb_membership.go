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
	"testing"
	"time"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// MemberView is one replica of a shard as go-qrdb's membership service
// reports it.
type MemberView struct {
	ID       string
	Address  string
	IsLeader bool
}

// ClusterView is a shard's members and leader. LeaderID is empty when the
// shard has no leader.
type ClusterView struct {
	ShardID  uint64
	LeaderID string
	Members  []MemberView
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
func shardView(ctx context.Context, c quicbaas.Client, shardID uint64) (*ClusterView, error) {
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

	// Members reads qrdb.v1 Peers, which go-qrdb leaves tenant scoped, and
	// reports the leader on each member. Membership.Leader is not called: it
	// reads GetShardState, which only the system tenant may call, and this
	// view is read as the tenant operator.
	members, err := clients.Membership.Members(ctx, shardID)
	if err != nil {
		return nil, fmt.Errorf("shard %d members: %w", shardID, err)
	}

	view := &ClusterView{
		ShardID: shardID,
		Members: make([]MemberView, 0, len(members)),
	}
	for _, member := range members {
		id := strconv.FormatUint(member.ReplicaID, 10)
		if member.IsLeader {
			view.LeaderID = id
		}
		view.Members = append(view.Members, MemberView{
			ID:       id,
			Address:  member.Address,
			IsLeader: member.IsLeader,
		})
	}
	return view, nil
}

// shardViews reads each of the shards through shardView, once per shard. It
// stops at the first error, so a node that cannot answer for every shard is
// treated as unavailable.
func shardViews(ctx context.Context, c quicbaas.Client, shardIDs []uint64) (map[uint64]*ClusterView, error) {
	views := make(map[uint64]*ClusterView, len(shardIDs))
	for _, shardID := range shardIDs {
		view, err := shardView(ctx, c, shardID)
		if err != nil {
			return nil, err
		}
		views[shardID] = view
	}
	return views, nil
}

// ShardView reads the shard's members and leader through go-qrdb's
// membership service, for a test outside this package. It replaces the
// removed QuicBaaS ClusterStatus RPC.
func ShardView(ctx context.Context, c quicbaas.Client, shardID uint64) (*ClusterView, error) {
	return shardView(ctx, c, shardID)
}

// OperatorClient opens an SDK client on endpoint as the tenant operator,
// whose Operator role holds admin:status, the permission go-qrdb's
// membership reads require. The client closes when the test ends. It must
// be called from the test goroutine.
func OperatorClient(t *testing.T, endpoint string) quicbaas.Client {
	t.Helper()
	return operatorClient(t, endpoint, tenantOperatorAuth.mustBearer(t, GetRESTEndpoints()[0]))
}

// OperatorClientAt is OperatorClient with the bearer logged in at loginURL,
// the REST endpoint of the node at endpoint, so the node called is the node
// that issued the bearer.
func OperatorClientAt(t *testing.T, endpoint, loginURL string) quicbaas.Client {
	t.Helper()
	bearer, err := tenantOperatorAuth.bearerAt(context.Background(), GetRESTEndpoints()[0], loginURL)
	if err != nil {
		t.Fatalf("OperatorClientAt: %s bearer at %s: %v", tenantOperatorAuth.name, loginURL, err)
	}
	return operatorClient(t, endpoint, bearer)
}

// OperatorClientAtWithin is OperatorClientAt for a node that is still
// starting, such as right after a container restart: until within has passed
// it logs in at loginURL and connects to endpoint, waiting 2 seconds between
// failed attempts, and fails the test with the attempt count and the last
// error when the deadline passes. The client closes when the test ends.
func OperatorClientAtWithin(t *testing.T, endpoint, loginURL string, within time.Duration) quicbaas.Client {
	t.Helper()
	deadline := time.Now().Add(within)
	var lastErr error
	for attempt := 1; ; attempt++ {
		bearer, err := tenantOperatorAuth.bearerAt(context.Background(), GetRESTEndpoints()[0], loginURL)
		if err != nil {
			lastErr = fmt.Errorf("%s bearer at %s: %w", tenantOperatorAuth.name, loginURL, err)
		} else {
			client, err := connectToNode(context.Background(), endpoint, 10*time.Second, 1, 500*time.Millisecond,
				quicbaas.WithAuthToken(bearer))
			if err == nil {
				t.Cleanup(func() { _ = client.Close() })
				return client
			}
			lastErr = fmt.Errorf("connect to %s: %w", endpoint, err)
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("OperatorClientAtWithin: no client within %v after %d attempts: %v", within, attempt, lastErr)
		}
		time.Sleep(2 * time.Second)
	}
}

func operatorClient(t *testing.T, endpoint, bearer string) quicbaas.Client {
	t.Helper()
	client, err := connectToNode(context.Background(), endpoint, 10*time.Second, 1, 500*time.Millisecond,
		quicbaas.WithAuthToken(bearer))
	if err != nil {
		t.Fatalf("connect to %s: %v", endpoint, err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}
