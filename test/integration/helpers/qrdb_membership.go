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

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"google.golang.org/grpc/codes"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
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

	// Members reads qrdb.v1 Peers, which requires admin:peers, and reports
	// the leader on each member. Membership.Leader is not called: it reads
	// GetShardState, which only the system tenant may call, and this view
	// is read as the tenant admin (MembershipClient).
	members, err := clients.Membership.Members(ctx, shardID)
	if err != nil {
		return nil, fmt.Errorf("shard %d members: %w", shardID, recognisedRefusal("Members", err))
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

// recognisedRefusal returns err so that the SDK's predicates recognise a
// refusal by go-qrdb's own client: that client reports a refused call as a
// go-qrdb transport.RequestError whose StatusCode is the gRPC code, which
// sdkerrors.IsForbidden and sdkerrors.IsUnauthorized do not see. A
// PermissionDenied or Unauthenticated refusal is wrapped in the matching
// SDK error, the cause still wrapped; any other error is returned as is.
func recognisedRefusal(op string, err error) error {
	var reqErr *qrdbtransport.RequestError
	if !errors.As(err, &reqErr) {
		return err
	}
	switch codes.Code(reqErr.StatusCode) {
	case codes.PermissionDenied:
		return sdkerrors.Wrap(err, sdkerrors.CodeForbidden, op, "go-qrdb refused the call")
	case codes.Unauthenticated:
		return sdkerrors.Wrap(err, sdkerrors.CodeUnauthorized, op, "go-qrdb refused the credential")
	default:
		return err
	}
}

// MembershipClient opens an SDK client on endpoint as the tenant admin,
// whose Admin role holds admin:peers, the permission go-qrdb's membership
// reads require; the tenant operator's Operator role holds admin:status but
// not admin:peers. The Admin role holds no KV verb, so a test that also
// reads or writes data does that on a tenant operator's client of its own.
// The client closes when the test ends. It must be called from the test
// goroutine.
func MembershipClient(t *testing.T, endpoint string) quicbaas.Client {
	t.Helper()
	return membershipClient(t, endpoint, tenantPrincipalAuth.mustBearer(t, GetRESTEndpoints()[0]))
}

// MembershipClientAt is MembershipClient with the bearer logged in at
// loginURL, the REST endpoint of the node at endpoint, so the node called is
// the node that issued the bearer.
func MembershipClientAt(t *testing.T, endpoint, loginURL string) quicbaas.Client {
	t.Helper()
	bearer, err := tenantPrincipalAuth.bearerAt(context.Background(), GetRESTEndpoints()[0], loginURL)
	if err != nil {
		t.Fatalf("MembershipClientAt: %s bearer at %s: %v", tenantPrincipalAuth.name, loginURL, err)
	}
	return membershipClient(t, endpoint, bearer)
}

// MembershipClientAtWithin is MembershipClientAt for a node that is still
// starting, such as right after a container restart: until within has passed
// it logs in at loginURL and connects to endpoint, waiting 2 seconds between
// failed attempts, and fails the test with the attempt count and the last
// error when the deadline passes. The client closes when the test ends.
func MembershipClientAtWithin(t *testing.T, endpoint, loginURL string, within time.Duration) quicbaas.Client {
	t.Helper()
	deadline := time.Now().Add(within)
	var lastErr error
	for attempt := 1; ; attempt++ {
		bearer, err := tenantPrincipalAuth.bearerAt(context.Background(), GetRESTEndpoints()[0], loginURL)
		if err != nil {
			lastErr = fmt.Errorf("%s bearer at %s: %w", tenantPrincipalAuth.name, loginURL, err)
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
			t.Fatalf("MembershipClientAtWithin: no client within %v after %d attempts: %v", within, attempt, lastErr)
		}
		time.Sleep(2 * time.Second)
	}
}

func membershipClient(t *testing.T, endpoint, bearer string) quicbaas.Client {
	t.Helper()
	client, err := connectToNode(context.Background(), endpoint, 10*time.Second, 1, 500*time.Millisecond,
		quicbaas.WithAuthToken(bearer))
	if err != nil {
		t.Fatalf("connect to %s: %v", endpoint, err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}
