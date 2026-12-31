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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// startFakeCluster serves fake as node 1 (the node a test talks to) and as
// node 3, with an unreachable node 2, and returns the base URLs of 1 and 3.
func startFakeCluster(t *testing.T, fake *fakeTenantSetupServer) (node1, node3 string) {
	t.Helper()
	node1 = startFakeTenantSetupServer(t, fake)
	// httptest servers share one certificate, so node 1's trust covers it.
	srv := httptest.NewTLSServer(fake)
	t.Cleanup(srv.Close)
	t.Setenv("QUICBAAS_NODE1_URL", node1)
	t.Setenv("QUICBAAS_NODE2_URL", "https://127.0.0.1:1")
	t.Setenv("QUICBAAS_NODE3_URL", srv.URL+"/")
	return node1, srv.URL
}

func hostOf(baseURL string) string { return strings.TrimPrefix(baseURL, "https://") }

// TestTenantLifecycle_WritesGoToTheTenantShardLeader pins #3593: the provision
// and the delete of a tenant are sent to the tenant shard's leader, not to
// the follower the test talks to, where each of their writes takes hundreds of
// milliseconds. The admin's login stays on the test's node.
func TestTenantLifecycle_WritesGoToTheTenantShardLeader(t *testing.T) {
	fake := &fakeTenantSetupServer{
		clusterStatus: `{"leader_id":"2","shards":[{"shard_id":200,"leader_id":2},{"shard_id":1,"leader_id":3}]}`,
	}
	node1, node3 := startFakeCluster(t, fake)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	_, err := ProvisionTenant(ctx, node1+"/", "t1", "system-bearer")
	require.NoError(t, err)
	require.NoError(t, DeleteTenant(ctx, node1, "t1", "system-bearer"))

	require.Equal(t, []string{
		"GET " + hostOf(node1) + " /api/v1/cluster/status",
		"POST " + hostOf(node3) + " /api/v1/tenants/t1/provision",
		"POST " + hostOf(node1) + " /api/v1/iam/login/piv",
		"GET " + hostOf(node1) + " /api/v1/cluster/status",
		"DELETE " + hostOf(node3) + " /api/v1/tenants/t1",
	}, fake.requests.matching())
	require.Equal(t, node3, TenantWriteEndpoint(ctx, node1))
}

// TestTenantWriteEndpoint_KeepsTheNodeWithoutALeader pins that a lookup that
// names no usable leader keeps the test's own node and says why in the log.
func TestTenantWriteEndpoint_KeepsTheNodeWithoutALeader(t *testing.T) {
	cases := []struct{ name, status, wantLog string }{
		{"status_refused", "", "returned 404"},
		{"not_json", "<html>", "decode cluster status"},
		{"no_shards", `{"shards":[]}`, "leader 0 is not a known node"},
		{"no_leader", `{"shards":[{"shard_id":1,"leader_id":0}]}`, "leader 0 is not a known node"},
		{"other_shard_only", `{"shards":[{"shard_id":2,"leader_id":3}]}`, "leader 0 is not a known node"},
		{"leader_outside_the_nodes", `{"shards":[{"shard_id":1,"leader_id":4}]}`, "leader 4 is not a known node"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node1, _ := startFakeCluster(t, &fakeTenantSetupServer{clusterStatus: tc.status})
			var log lineLog
			ctx := withRetryLog(context.Background(), log.logf)
			require.Equal(t, node1, tenantWriteEndpoint(ctx, node1, "system-bearer"))
			require.Len(t, log.matching("leader lookup failed, using "+node1, tc.wantLog), 1, "log %q", log.lines)
		})
	}
}

// TestTenantWriteEndpoint_StandaloneServerIsNotAsked pins that a server that
// is not a node of the integration cluster (an embedded or self-registration
// daemon) gets its own tenant calls and no leader lookup.
// TestTenantWriteEndpoint_KeepsTheNodeWhenTheLoginFails pins that a fixture
// whose system-admin login fails gets its own node back and asks for no leader.
func TestTenantWriteEndpoint_KeepsTheNodeWhenTheLoginFails(t *testing.T) {
	fake := &fakeTenantSetupServer{
		loginUnavailable: 1 << 20,
		clusterStatus:    `{"shards":[{"shard_id":1,"leader_id":3}]}`,
	}
	node1, _ := startFakeCluster(t, fake)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	require.Equal(t, node1, TenantWriteEndpoint(ctx, node1))
	require.NotZero(t, fake.logins.Load(), "the login was never tried")
	require.Empty(t, fake.requests.matching("/api/v1/cluster/status"))
}

func TestTenantWriteEndpoint_StandaloneServerIsNotAsked(t *testing.T) {
	fake := &fakeTenantSetupServer{clusterStatus: `{"shards":[{"shard_id":1,"leader_id":3}]}`}
	node1, _ := startFakeCluster(t, fake)
	t.Setenv("QUICBAAS_NODE1_URL", "https://127.0.0.1:1")

	require.Equal(t, node1, tenantWriteEndpoint(context.Background(), node1, "system-bearer"))
	require.Empty(t, fake.requests.matching())
}

// TestTenantWriteEndpoint_BoundsASilentNode pins that a node that never
// answers the lookup costs leaderLookupTimeout, not the setup's deadline.
func TestTenantWriteEndpoint_BoundsASilentNode(t *testing.T) {
	old := leaderLookupTimeout
	leaderLookupTimeout = 50 * time.Millisecond
	t.Cleanup(func() { leaderLookupTimeout = old })

	srv := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	trustOnlyForTest(t, srv.Certificate())
	t.Setenv("QUICBAAS_NODE1_URL", srv.URL)

	var log lineLog
	ctx, cancel := context.WithTimeout(withRetryLog(context.Background(), log.logf), 20*time.Second)
	defer cancel()
	require.Equal(t, srv.URL, tenantWriteEndpoint(ctx, srv.URL, "system-bearer"))
	require.NoError(t, ctx.Err(), "the lookup used up the setup's deadline")
	require.Len(t, log.matching("leader lookup failed", "deadline exceeded"), 1, "log %q", log.lines)
}
