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

package mcp

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

const clusterTestToken = "tok-1649"

// clusterBigID is above 2^53, where a float64 decode would round it.
const clusterBigID uint64 = 1<<53 + 1

type clusterAuthKey struct{}

type clusterToolCall struct {
	tool string
	args map[string]any
	auth string
}

var clusterTools = []string{
	"qrdb_peers", "qrdb_shard_state", "qrdb_add_member", "qrdb_remove_member",
	"qrdb_rebalance_plan", "qrdb_rebalance_execute", "qrdb_rebalance_report", "qrdb_rebalance_shard_stats",
}

// newClusterMCPServer serves the cluster tools with reply and records each
// call with its Authorization header.
func newClusterMCPServer(t *testing.T, reply func(tool string) *mcpgo.CallToolResult) (string, func() []clusterToolCall) {
	t.Helper()
	var (
		mu    sync.Mutex
		calls []clusterToolCall
	)
	srv := mcpserver.NewMCPServer("qrdb-cluster", "1.0.0")
	for _, name := range clusterTools {
		srv.AddTool(mcpgo.NewTool(name), func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
			auth, _ := ctx.Value(clusterAuthKey{}).(string)
			mu.Lock()
			calls = append(calls, clusterToolCall{tool: req.Params.Name, args: req.GetArguments(), auth: auth})
			mu.Unlock()
			return reply(req.Params.Name), nil
		})
	}
	httpSrv := servertest.NewTestStreamableHTTPServer(srv,
		mcpserver.WithHTTPContextFunc(func(ctx context.Context, r *http.Request) context.Context {
			return context.WithValue(ctx, clusterAuthKey{}, r.Header.Get("Authorization"))
		}),
	)
	t.Cleanup(httpSrv.Close)
	return httpSrv.URL, func() []clusterToolCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]clusterToolCall(nil), calls...)
	}
}

func newClusterMCPClient(t *testing.T, url string, opts ...Option) *QRDBClusterClient {
	t.Helper()
	if len(opts) == 0 {
		opts = []Option{WithAuthToken(clusterTestToken)}
	}
	tr, err := New(&transport.Config{Address: url, Timeout: 5 * time.Second}, append(opts, WithInsecurePlaintextCredentials())...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	return tr.QRDBCluster()
}

func textReply(text string) func(string) *mcpgo.CallToolResult {
	return func(string) *mcpgo.CallToolResult { return mcpgo.NewToolResultText(text) }
}

const mcpPeersJSON = `{"Shards":[{"ShardID":1,"LeaderID":2,"Peers":[{"ReplicaID":2,"Address":"n2:7000","IsLeader":true}]},` +
	`{"ShardID":9007199254740993,"LeaderID":9007199254740993,"Peers":[{"ReplicaID":9007199254740993,"Address":"n9:7000","IsLeader":true},{"ReplicaID":3,"Address":"n3:7000","IsLeader":false}]}]}`

func TestQRDBClusterClient_MCP_MembersReturnsTheShardAskedForWithTheToken(t *testing.T) {
	url, calls := newClusterMCPServer(t, textReply(mcpPeersJSON))
	c := newClusterMCPClient(t, url)
	members, err := c.Members(context.Background(), clusterBigID)
	require.NoError(t, err)
	assert.Equal(t, []qrdbcluster.Member{
		{ReplicaID: clusterBigID, Address: "n9:7000", IsLeader: true},
		{ReplicaID: 3, Address: "n3:7000"},
	}, members)
	got := calls()
	require.Len(t, got, 1)
	assert.Equal(t, "qrdb_peers", got[0].tool)
	assert.Equal(t, "Bearer "+clusterTestToken, got[0].auth)
}

// TestQRDBClusterClient_MCP_PasswordLoginIsRefusedAndNothingIsSent pins that
// a cluster client whose transport has only a user name and password is
// refused before anything is sent: MCP has no password login.
func TestQRDBClusterClient_MCP_PasswordLoginIsRefusedAndNothingIsSent(t *testing.T) {
	const password = "s3cr3t"
	for name, call := range clusterClientCalls() {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			t.Cleanup(srv.Close)

			err := call(newClusterMCPClient(t, srv.URL, WithCredentials("alice", password)))
			require.True(t, sdkerrors.IsPasswordLoginUnsupported(err), "%s: got %v, want a PasswordLoginUnsupportedError", name, err)
			assert.True(t, sdkerrors.IsUnimplemented(err), "%s: code = %v, want Unimplemented", name, sdkerrors.Code(err))
			assert.NotContains(t, err.Error(), password, "%s: the error text contains the password", name)
			assert.Zero(t, requests.Load(), "%s: the server received a request", name)
		})
	}
}

func TestQRDBClusterClient_MCP_MembersOfAMissingShardIsShardNotFound(t *testing.T) {
	url, _ := newClusterMCPServer(t, textReply(mcpPeersJSON))
	_, err := newClusterMCPClient(t, url).Members(context.Background(), 4)
	var nf *qrdbcluster.ShardNotFoundError
	require.True(t, stderrors.As(err, &nf), "got %v, want ShardNotFoundError", err)
	assert.Equal(t, uint64(4), nf.ShardID)
}

func TestQRDBClusterClient_MCP_LeaderDecodesAnIDAbove2To53(t *testing.T) {
	url, calls := newClusterMCPServer(t, textReply(`{"ShardID":9007199254740993,"LeaderID":9007199254740993,"HasLeader":true}`))
	leader, has, err := newClusterMCPClient(t, url).Leader(context.Background(), clusterBigID)
	require.NoError(t, err)
	assert.True(t, has)
	assert.Equal(t, clusterBigID, leader)
	assert.Equal(t, map[string]any{"shard_id": "9007199254740993"}, calls()[0].args)
}

// clusterClientCalls calls each of the eight methods of the cluster client
// once, by method name.
func clusterClientCalls() map[string]func(*QRDBClusterClient) error {
	return map[string]func(*QRDBClusterClient) error{
		"Members":            func(c *QRDBClusterClient) error { _, err := c.Members(context.Background(), 1); return err },
		"Leader":             func(c *QRDBClusterClient) error { _, _, err := c.Leader(context.Background(), 1); return err },
		"AddReplica":         func(c *QRDBClusterClient) error { return c.AddReplica(context.Background(), 1, 4, "n4:7000", "") },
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
}

func TestQRDBClusterClient_MCP_EmptyOrUnreadableReplyIsAnError(t *testing.T) {
	for _, text := range []string{"", "null", "{not json"} {
		for name, call := range clusterClientCalls() {
			t.Run(name+"/"+text, func(t *testing.T) {
				url, got := newClusterMCPServer(t, textReply(text))
				require.Error(t, call(newClusterMCPClient(t, url)), "%s accepted the reply %q", name, text)
				assert.Len(t, got(), 1, "%s never reached the server", name)
			})
		}
	}
}

func TestQRDBClusterClient_MCP_AddReplicaSendsExactIDsAndAcceptsOK(t *testing.T) {
	url, calls := newClusterMCPServer(t, textReply("ok"))
	require.NoError(t, newClusterMCPClient(t, url).AddReplica(context.Background(), clusterBigID, clusterBigID, "n4:7000", "spki:ab"))
	got := calls()
	require.Len(t, got, 1)
	assert.Equal(t, "qrdb_add_member", got[0].tool)
	assert.Equal(t, "Bearer "+clusterTestToken, got[0].auth)
	assert.Equal(t, map[string]any{
		"shard_id": "9007199254740993", "replica_id": "9007199254740993", "raft_addr": "n4:7000", "identity": "spki:ab",
	}, got[0].args)
}

func TestQRDBClusterClient_MCP_RemoveReplicaSendsTheShardID(t *testing.T) {
	url, calls := newClusterMCPServer(t, textReply("ok"))
	require.NoError(t, newClusterMCPClient(t, url).RemoveReplica(context.Background(), 7, 4))
	got := calls()
	require.Len(t, got, 1)
	assert.Equal(t, "qrdb_remove_member", got[0].tool)
	assert.Equal(t, map[string]any{"shard_id": "7", "replica_id": "4"}, got[0].args)
}

func TestQRDBClusterClient_MCP_ChangeNotReportingSuccessIsAnError(t *testing.T) {
	url, _ := newClusterMCPServer(t, textReply("replica 4 is not reachable"))
	c := newClusterMCPClient(t, url)
	err := c.AddReplica(context.Background(), 7, 4, "n4:7000", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "replica 4 is not reachable")
	err = c.RemoveReplica(context.Background(), 7, 4)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "replica 4 is not reachable")
}

func TestQRDBClusterClient_MCP_RefusalIsForbiddenOrUnauthorized(t *testing.T) {
	for _, tc := range []struct {
		code int
		is   func(error) bool
		name string
	}{
		{MCPPermissionDenied, sdkerrors.IsForbidden, "IsForbidden"},
		{MCPInvalidToken, sdkerrors.IsUnauthorized, "IsUnauthorized"},
	} {
		url, _ := newClusterMCPServer(t, func(string) *mcpgo.CallToolResult {
			res := mcpgo.NewToolResultError("refused")
			res.StructuredContent = map[string]any{"error": map[string]any{"code": tc.code, "message": "refused"}}
			return res
		})
		c := newClusterMCPClient(t, url)
		_, err := c.Members(context.Background(), 1)
		assert.True(t, tc.is(err), "Members on %d: got %v, want %s", tc.code, err, tc.name)
		err = c.AddReplica(context.Background(), 1, 4, "n4:7000", "")
		assert.True(t, tc.is(err), "AddReplica on %d: got %v, want %s", tc.code, err, tc.name)
		_, err = c.GetImbalanceReport(context.Background())
		assert.True(t, tc.is(err), "GetImbalanceReport on %d: got %v, want %s", tc.code, err, tc.name)
	}
}

func TestQRDBClusterClient_MCP_Rebalance(t *testing.T) {
	url, calls := newClusterMCPServer(t, func(tool string) *mcpgo.CallToolResult {
		switch tool {
		case "qrdb_rebalance_plan":
			return mcpgo.NewToolResultText(`{"Moves":[{"ShardID":9007199254740993,"FromNode":"a","ToNode":"b","EstimatedBytes":10}],"EstimatedDuration":1500000000,"CurrentImbalance":0.4}`)
		case "qrdb_rebalance_execute":
			return mcpgo.NewToolResultText(`{"MovesCompleted":1,"MovesFailed":0,"Duration":20000000,"FinalImbalance":0.1}`)
		case "qrdb_rebalance_report":
			return mcpgo.NewToolResultText(`{"Nodes":[{"NodeID":"a","Address":"n1","ShardCount":2,"TotalKeys":9007199254740993,"TotalBytes":5,"LeaderCount":1}],"ImbalanceScore":0.4,"Hotspots":["a"]}`)
		case "qrdb_rebalance_shard_stats":
			return mcpgo.NewToolResultText(`{"ShardID":9007199254740993,"KeyCount":3,"ByteCount":4,"LeaderID":9007199254740993,"ReplicaCount":3}`)
		}
		return mcpgo.NewToolResultError("unexpected tool " + tool)
	})
	c := newClusterMCPClient(t, url)
	ctx := context.Background()
	plan, err := c.CreateRebalancePlan(ctx, &qrdbcluster.RebalancePlanRequest{MaxMoves: 3, TargetBalance: 10})
	require.NoError(t, err)
	require.Len(t, plan.Moves, 1)
	assert.Equal(t, clusterBigID, plan.Moves[0].ShardID)
	assert.Equal(t, 1500*time.Millisecond, plan.EstimatedDuration)
	res, err := c.ExecuteRebalance(ctx, plan)
	require.NoError(t, err)
	assert.Equal(t, 1, res.MovesCompleted)
	rep, err := c.GetImbalanceReport(ctx)
	require.NoError(t, err)
	require.Len(t, rep.Nodes, 1)
	assert.Equal(t, clusterBigID, rep.Nodes[0].TotalKeys)
	st, err := c.GetShardStats(ctx, clusterBigID)
	require.NoError(t, err)
	assert.Equal(t, clusterBigID, st.LeaderID)

	got := calls()
	require.Len(t, got, 4)
	for _, call := range got {
		assert.Equal(t, "Bearer "+clusterTestToken, call.auth, call.tool)
	}
	assert.Equal(t, map[string]any{"max_moves": float64(3), "target_balance": float64(10)}, got[0].args)
	var sent struct{ Moves []struct{ ShardID uint64 } }
	planText, _ := got[1].args["plan"].(string)
	require.NoError(t, json.Unmarshal([]byte(planText), &sent))
	require.Len(t, sent.Moves, 1)
	assert.Equal(t, clusterBigID, sent.Moves[0].ShardID)
	assert.Equal(t, map[string]any{"shard_id": "9007199254740993"}, got[3].args)

	_, err = c.CreateRebalancePlan(ctx, nil)
	assert.True(t, sdkerrors.IsInvalidInput(err), "nil plan request: %v", err)
	_, err = c.ExecuteRebalance(ctx, nil)
	assert.True(t, sdkerrors.IsInvalidInput(err), "nil plan: %v", err)
	assert.Len(t, calls(), 4, "a nil request reached the server")
}
