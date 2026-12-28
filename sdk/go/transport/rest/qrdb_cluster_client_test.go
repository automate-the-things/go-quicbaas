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

package rest

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

const clusterToken = "tok-1649"

// bigID is above 2^53, where a float64 decode would round it.
const bigID uint64 = 1<<53 + 1

type clusterRequest struct {
	method, path, auth string
	body               map[string]any
}

// newClusterServer serves reply(path) for every request and records each
// request with its bearer and decoded body.
func newClusterServer(t *testing.T, reply func(path string) (int, string)) (*QRDBClusterClient, func() []clusterRequest) {
	t.Helper()
	var (
		mu   sync.Mutex
		reqs []clusterRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if len(raw) > 0 {
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			_ = dec.Decode(&body)
		}
		mu.Lock()
		reqs = append(reqs, clusterRequest{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"), body: body})
		mu.Unlock()
		status, text := reply(r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(text))
	}))
	t.Cleanup(srv.Close)
	tr, err := New(&transport.Config{Address: srv.URL, MaxRetries: 0}, WithAuthToken(clusterToken), WithInsecurePlaintextCredentials())
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	return tr.QRDBCluster(), func() []clusterRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]clusterRequest(nil), reqs...)
	}
}

func clusterOK(body string) func(string) (int, string) {
	return func(string) (int, string) { return http.StatusOK, body }
}

const peersJSON = `{"shards":[{"shard_id":1,"leader_id":2,"peers":[{"replica_id":2,"address":"n2:7000","is_leader":true}]},` +
	`{"shard_id":9007199254740993,"leader_id":9007199254740993,"peers":[{"replica_id":9007199254740993,"address":"n9:7000","is_leader":true},{"replica_id":3,"address":"n3:7000"}]}]}`

func TestQRDBClusterClient_REST_MembersReturnsTheShardAskedFor(t *testing.T) {
	c, reqs := newClusterServer(t, clusterOK(peersJSON))
	members, err := c.Members(context.Background(), bigID)
	require.NoError(t, err)
	assert.Equal(t, []qrdbcluster.Member{
		{ReplicaID: bigID, Address: "n9:7000", IsLeader: true},
		{ReplicaID: 3, Address: "n3:7000"},
	}, members)
	got := reqs()
	require.Len(t, got, 1)
	assert.Equal(t, http.MethodGet, got[0].method)
	assert.Equal(t, "/peers", got[0].path)
	assert.Equal(t, "Bearer "+clusterToken, got[0].auth)
}

func TestQRDBClusterClient_REST_MembersOfAMissingShardIsShardNotFound(t *testing.T) {
	c, _ := newClusterServer(t, clusterOK(peersJSON))
	_, err := c.Members(context.Background(), 4)
	var nf *qrdbcluster.ShardNotFoundError
	require.True(t, stderrors.As(err, &nf), "got %v, want ShardNotFoundError", err)
	assert.Equal(t, uint64(4), nf.ShardID)
}

func TestQRDBClusterClient_REST_LeaderDecodesAnIDAbove2To53(t *testing.T) {
	c, reqs := newClusterServer(t, clusterOK(`{"shard_id":9007199254740993,"leader_id":9007199254740993,"has_leader":true}`))
	leader, has, err := c.Leader(context.Background(), bigID)
	require.NoError(t, err)
	assert.True(t, has)
	assert.Equal(t, bigID, leader)
	assert.Equal(t, "/admin/shards/9007199254740993/state", reqs()[0].path)
}

func TestQRDBClusterClient_REST_EmptyOrUnreadableReplyIsAnError(t *testing.T) {
	calls := map[string]func(*QRDBClusterClient) error{
		"Members": func(c *QRDBClusterClient) error { _, err := c.Members(context.Background(), 1); return err },
		"Leader":  func(c *QRDBClusterClient) error { _, _, err := c.Leader(context.Background(), 1); return err },
		"AddReplica": func(c *QRDBClusterClient) error {
			return c.AddReplica(context.Background(), 1, 4, "n4:7000", "")
		},
		"RemoveReplica":      func(c *QRDBClusterClient) error { return c.RemoveReplica(context.Background(), 1, 4) },
		"GetShardStats":      func(c *QRDBClusterClient) error { _, err := c.GetShardStats(context.Background(), 1); return err },
		"GetImbalanceReport": func(c *QRDBClusterClient) error { _, err := c.GetImbalanceReport(context.Background()); return err },
		"CreateRebalancePlan": func(c *QRDBClusterClient) error {
			_, err := c.CreateRebalancePlan(context.Background(), &qrdbcluster.RebalancePlanRequest{})
			return err
		},
		"ExecuteRebalance": func(c *QRDBClusterClient) error {
			_, err := c.ExecuteRebalance(context.Background(), &qrdbcluster.RebalancePlan{})
			return err
		},
	}
	for _, body := range []string{"", "null", "{not json"} {
		for name, call := range calls {
			t.Run(name+"/"+body, func(t *testing.T) {
				c, reqs := newClusterServer(t, clusterOK(body))
				err := call(c)
				require.Error(t, err, "%s accepted the reply %q", name, body)
				assert.Len(t, reqs(), 1, "%s never reached the server", name)
			})
		}
	}
}

func TestQRDBClusterClient_REST_AddReplicaSendsTheRequestAndAcceptsOK(t *testing.T) {
	c, reqs := newClusterServer(t, clusterOK(`{"status":"ok"}`))
	require.NoError(t, c.AddReplica(context.Background(), bigID, bigID, "n4:7000", "spki:ab"))
	got := reqs()
	require.Len(t, got, 1)
	assert.Equal(t, http.MethodPost, got[0].method)
	assert.Equal(t, "/membership/add", got[0].path)
	assert.Equal(t, "Bearer "+clusterToken, got[0].auth)
	assert.Equal(t, map[string]any{
		"shard_id": json.Number("9007199254740993"), "replica_id": json.Number("9007199254740993"),
		"address": "n4:7000", "identity": "spki:ab",
	}, got[0].body)
}

func TestQRDBClusterClient_REST_RemoveReplicaSendsTheShardID(t *testing.T) {
	c, reqs := newClusterServer(t, clusterOK(`{"status":"ok"}`))
	require.NoError(t, c.RemoveReplica(context.Background(), 7, 4))
	got := reqs()
	require.Len(t, got, 1)
	assert.Equal(t, "/membership/remove", got[0].path)
	assert.Equal(t, map[string]any{"shard_id": json.Number("7"), "replica_id": json.Number("4")}, got[0].body)
}

func TestQRDBClusterClient_REST_ChangeNotReportingSuccessIsAnError(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"status":"failed","message":"replica 4 is not reachable"}`, "replica 4 is not reachable"},
		{`{"error":"shard 7 is busy"}`, "shard 7 is busy"},
		{`{}`, "did not report success"},
	} {
		t.Run(tc.body, func(t *testing.T) {
			c, _ := newClusterServer(t, clusterOK(tc.body))
			err := c.AddReplica(context.Background(), 7, 4, "n4:7000", "")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			err = c.RemoveReplica(context.Background(), 7, 4)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestQRDBClusterClient_REST_RefusalIsForbiddenOrUnauthorized(t *testing.T) {
	for _, tc := range []struct {
		status int
		is     func(error) bool
		name   string
	}{
		{http.StatusForbidden, sdkerrors.IsForbidden, "IsForbidden"},
		{http.StatusUnauthorized, sdkerrors.IsUnauthorized, "IsUnauthorized"},
	} {
		c, _ := newClusterServer(t, func(string) (int, string) { return tc.status, `{"error":"refused"}` })
		_, err := c.Members(context.Background(), 1)
		assert.True(t, tc.is(err), "Members on %d: got %v, want %s", tc.status, err, tc.name)
		err = c.AddReplica(context.Background(), 1, 4, "n4:7000", "")
		assert.True(t, tc.is(err), "AddReplica on %d: got %v, want %s", tc.status, err, tc.name)
		_, err = c.GetImbalanceReport(context.Background())
		assert.True(t, tc.is(err), "GetImbalanceReport on %d: got %v, want %s", tc.status, err, tc.name)
	}
}

func TestQRDBClusterClient_REST_Rebalance(t *testing.T) {
	c, reqs := newClusterServer(t, func(path string) (int, string) {
		switch path {
		case "/v1/rebalance/plan":
			return http.StatusOK, `{"moves":[{"shard_id":9007199254740993,"from_node":"a","to_node":"b","estimated_bytes":10}],"estimated_duration_ms":1500,"current_imbalance":0.4}`
		case "/v1/rebalance/execute":
			return http.StatusOK, `{"moves_completed":1,"moves_failed":0,"duration_ms":20,"final_imbalance":0.1}`
		case "/v1/rebalance/report":
			return http.StatusOK, `{"nodes":[{"node_id":"a","address":"n1","shard_count":2,"total_keys":9007199254740993,"total_bytes":5,"leader_count":1}],"imbalance_score":0.4,"hotspots":["a"]}`
		case "/v1/rebalance/shards/9007199254740993":
			return http.StatusOK, `{"shard_id":9007199254740993,"key_count":3,"byte_count":4,"leader_id":9007199254740993,"replica_count":3}`
		}
		return http.StatusNotFound, `{"error":"no route"}`
	})
	ctx := context.Background()
	plan, err := c.CreateRebalancePlan(ctx, &qrdbcluster.RebalancePlanRequest{MaxMoves: 3, TargetBalance: 10})
	require.NoError(t, err)
	require.Len(t, plan.Moves, 1)
	assert.Equal(t, bigID, plan.Moves[0].ShardID)
	assert.Equal(t, int64(1500), plan.EstimatedDuration.Milliseconds())
	res, err := c.ExecuteRebalance(ctx, plan)
	require.NoError(t, err)
	assert.Equal(t, 1, res.MovesCompleted)
	rep, err := c.GetImbalanceReport(ctx)
	require.NoError(t, err)
	require.Len(t, rep.Nodes, 1)
	assert.Equal(t, bigID, rep.Nodes[0].TotalKeys)
	st, err := c.GetShardStats(ctx, bigID)
	require.NoError(t, err)
	assert.Equal(t, bigID, st.LeaderID)

	got := reqs()
	require.Len(t, got, 4)
	for _, r := range got {
		assert.Equal(t, "Bearer "+clusterToken, r.auth, r.path)
	}
	assert.Equal(t, map[string]any{"max_moves": json.Number("3"), "target_balance": json.Number("10")}, got[0].body)
	moves, _ := got[1].body["moves"].([]any)
	require.Len(t, moves, 1)
	assert.Equal(t, json.Number("9007199254740993"), moves[0].(map[string]any)["shard_id"])

	_, err = c.CreateRebalancePlan(ctx, nil)
	assert.True(t, sdkerrors.IsInvalidInput(err), "nil plan request: %v", err)
	_, err = c.ExecuteRebalance(ctx, nil)
	assert.True(t, sdkerrors.IsInvalidInput(err), "nil plan: %v", err)
	assert.Len(t, reqs(), 4, "a nil request reached the server")
}
