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

//go:build integration

package helpers

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// tenantShardID is the raft shard the nodes keep tenants, users and roles in.
const tenantShardID = 1

// clusterStatusPath is go-qrdb's node status route. QuicBaaS serves no cluster
// status of its own.
const clusterStatusPath = "/status"

// leaderLookupTimeout bounds leaderEndpoint's status call, so a node that does
// not answer costs a tenant's setup this long at most. It is a var so a test
// can shorten it.
var leaderLookupTimeout = 5 * time.Second

// UnknownLeaderError reports a cluster status that names no usable leader for
// the tenant shard.
type UnknownLeaderError struct {
	// URL is the endpoint that answered.
	URL string

	// LeaderID is the leader it named, 0 for none.
	LeaderID uint64
}

func (e *UnknownLeaderError) Error() string {
	return fmt.Sprintf("%s: shard %d leader %d is not a known node", e.URL, tenantShardID, e.LeaderID)
}

// TenantWriteEndpoint is tenantWriteEndpoint for a fixture that creates or
// deletes a tenant with its own HTTP client. The lookup is made with baseURL's
// system-admin bearer; when that login fails, it returns baseURL and leaves
// the failure to the fixture's own call.
func TenantWriteEndpoint(ctx context.Context, baseURL string) string {
	bearer, err := AuthSystemAdminContext(ctx, baseURL)
	if err != nil {
		return baseURL
	}
	return tenantWriteEndpoint(ctx, baseURL, bearer)
}

// tenantWriteEndpoint returns the base URL tenant provisioning and deletion
// are sent to: the tenant shard's leader when baseURL is a node of the
// integration cluster, else baseURL itself.
//
// Both operations are a sequence of replicated writes, and on a three-node
// cluster each write takes hundreds of milliseconds on a follower (as if it
// waited for the leader's next heartbeat to learn of the commit) and a few on
// the leader. The sequence so takes seconds on a follower and a fraction of
// one on the leader. Which node leads differs from run to run (#3593).
//
// A failed lookup is logged through ctx's retry logger and is not an error:
// every node accepts the operation, a follower only takes longer.
func tenantWriteEndpoint(ctx context.Context, baseURL, bearer string) string {
	baseURL = strings.TrimRight(baseURL, "/")
	nodes := GetRESTEndpoints()
	for i := range nodes {
		nodes[i] = strings.TrimRight(nodes[i], "/")
	}
	if !slices.Contains(nodes, baseURL) {
		return baseURL
	}
	leader, err := leaderEndpoint(ctx, baseURL, bearer, nodes)
	if err != nil {
		if logf := retryLogf(ctx); logf != nil {
			logf("leader lookup failed, using %s: %v", baseURL, err)
		}
		return baseURL
	}
	return leader
}

// leaderEndpoint asks go-qrdb's GET /status on baseURL which node leads the
// tenant shard and returns that node's entry of nodes, where node N is entry
// N-1. The route needs admin:status, which the system admin holds.
func leaderEndpoint(ctx context.Context, baseURL, bearer string, nodes []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, leaderLookupTimeout)
	defer cancel()

	endpoint := baseURL + clusterStatusPath
	body, err := getJSON(ctx, endpoint, bearer)
	if err != nil {
		return "", err
	}
	var status struct {
		Shards []struct {
			ShardID  uint64 `json:"shard_id"`
			LeaderID uint64 `json:"leader_id"`
		} `json:"shards"`
	}
	if err := json.Unmarshal(body, &status); err != nil {
		return "", &AuthError{Op: "decode cluster status", URL: endpoint, Cause: err}
	}
	var leaderID uint64
	for _, shard := range status.Shards {
		if shard.ShardID == tenantShardID {
			leaderID = shard.LeaderID
		}
	}
	if leaderID == 0 || leaderID > uint64(len(nodes)) {
		return "", &UnknownLeaderError{URL: endpoint, LeaderID: leaderID}
	}
	return nodes[leaderID-1], nil
}
