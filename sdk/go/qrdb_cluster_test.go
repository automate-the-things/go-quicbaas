// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-or-later

package quicbaas

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// clusterBearerRecorder records, per full gRPC method, the authorization
// metadata of every unary RPC the server receives.
type clusterBearerRecorder struct {
	mu  sync.Mutex
	got map[string][]string
}

func (r *clusterBearerRecorder) intercept(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	r.mu.Lock()
	if _, ok := r.got[info.FullMethod]; !ok {
		r.got[info.FullMethod] = []string{}
	}
	r.got[info.FullMethod] = append(r.got[info.FullMethod], md.Get("authorization")...)
	r.mu.Unlock()
	return handler(ctx, req)
}

func (r *clusterBearerRecorder) snapshot() map[string][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string][]string, len(r.got))
	for k, v := range r.got {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// serveQRDBClusterGRPC serves go-qrdb's gRPC service, with no admin or
// rebalance service configured, on lis and records every call's bearer.
func serveQRDBClusterGRPC(t *testing.T, lis net.Listener) *clusterBearerRecorder {
	t.Helper()
	rec := &clusterBearerRecorder{got: map[string][]string{}}
	srv := grpc.NewServer(grpc.UnaryInterceptor(rec.intercept))
	qrdbsdk.RegisterGRPCService(srv, nil, stubClusterAdmin{},
		qrdbsdk.WithRegisterRebalanceService(stubClusterRebalance{}))
	served := make(chan error, 1)
	go func() { served <- srv.Serve(lis) }()
	t.Cleanup(func() {
		srv.Stop()
		if err := <-served; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	return rec
}

// stubClusterAdmin answers Health (the client's connect probe) and Peers
// (shard 1 with no members); any other admin method panics, so a test reaching one
// fails loudly.
type stubClusterAdmin struct{ qrdbsdk.AdminServicer }

func (stubClusterAdmin) Health(context.Context) (*qrdbsdk.HealthStatus, error) {
	return &qrdbsdk.HealthStatus{}, nil
}

func (stubClusterAdmin) Peers(context.Context) (*qrdbsdk.PeersInfo, error) {
	return &qrdbsdk.PeersInfo{Shards: []qrdbservice.ShardPeers{{ShardID: 1}}}, nil
}

// stubClusterRebalance answers every rebalance method with an empty result.
type stubClusterRebalance struct{}

func (stubClusterRebalance) GetShardStats(context.Context, uint64) (*qrdbservice.ShardStats, error) {
	return &qrdbservice.ShardStats{}, nil
}

func (stubClusterRebalance) CreateRebalancePlan(context.Context, *qrdbservice.RebalancePlanOptions) (*qrdbservice.RebalancePlanResult, error) {
	return &qrdbservice.RebalancePlanResult{}, nil
}

func (stubClusterRebalance) ExecuteRebalance(context.Context, *qrdbservice.RebalancePlanResult) (*qrdbservice.RebalanceExecutionResult, error) {
	return &qrdbservice.RebalanceExecutionResult{}, nil
}

func (stubClusterRebalance) GetImbalanceReport(context.Context) (*qrdbservice.ImbalanceReportResult, error) {
	return &qrdbservice.ImbalanceReportResult{}, nil
}

const (
	qrdbPeersMethod           = "/qrdb.v1.QRDBService/Peers"
	qrdbImbalanceReportMethod = "/qrdb.v1.QRDBService/RebalanceGetImbalanceReport"
)

func listenQRDBCluster(t *testing.T, unix bool) (net.Listener, []Option) {
	t.Helper()
	if unix {
		socket := filepath.Join(shortSocketDir(t), "qrdb.sock")
		lis, err := net.Listen("unix", socket)
		require.NoError(t, err)
		return lis, []Option{WithUnix(socket)}
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	return lis, nil
}

// assertClusterBearer drives Members and GetImbalanceReport and checks that
// both RPCs carried want (nil: no authorization header at all).
func assertClusterBearer(t *testing.T, unix bool, want []string, options ...Option) {
	t.Helper()
	lis, extra := listenQRDBCluster(t, unix)
	rec := serveQRDBClusterGRPC(t, lis)
	c := newNetworkBackupClient(t, lis.Addr().String(), append(options, extra...)...)

	cl, err := c.QRDBCluster()
	require.NoError(t, err)
	require.NotNil(t, cl.Membership)
	require.NotNil(t, cl.Rebalance)
	ctx := context.Background()

	// The node serves stub admin and rebalance services, so both calls
	// succeed and the interceptor sees each RPC.
	_, err = cl.Membership.Members(ctx, 1)
	require.NoError(t, err)
	_, err = cl.Rebalance.GetImbalanceReport(ctx)
	require.NoError(t, err)

	got := rec.snapshot()
	for _, method := range []string{qrdbPeersMethod, qrdbImbalanceReportMethod} {
		vals, ok := got[method]
		require.True(t, ok, "no %s call recorded; saw %v", method, got)
		if want == nil {
			assert.Empty(t, vals, method)
		} else {
			assert.Equal(t, want, vals, method)
		}
	}
}

// Over gRPC, the WithAuthToken bearer rides the membership and rebalance RPCs.
func TestQRDBCluster_GRPCBearer(t *testing.T) {
	assertClusterBearer(t, false, []string{"Bearer t-cluster"}, WithAuthToken("t-cluster"))
}

// Over Unix, the WithAuthToken bearer rides the membership and rebalance RPCs.
func TestQRDBCluster_UnixBearer(t *testing.T) {
	assertClusterBearer(t, true, []string{"Bearer t-cluster"}, WithAuthToken("t-cluster"))
}

// Without a token no authorization header is sent.
func TestQRDBCluster_NoTokenNoHeader(t *testing.T) {
	assertClusterBearer(t, false, nil)
}

// A client with credentials that holds no REST or MCP transport gets
// Unimplemented, and the qrdb client is never built: go-qrdb's own REST
// cluster client would send the calls without the credentials.
func TestQRDBCluster_CredentialsWithoutTransportRefused(t *testing.T) {
	opts := defaultOptions()
	for _, apply := range []Option{WithREST(), WithAuthToken("t")} {
		require.NoError(t, apply(opts))
	}
	c := &client{opts: opts, address: "127.0.0.1:1"}
	cl, err := c.QRDBCluster()
	require.Error(t, err)
	assert.Nil(t, cl)
	assert.True(t, sdkerrors.IsUnimplemented(err), "got %v", err)
	assert.Nil(t, c.qrdb.client, "the qrdb client must not be built")
	assert.NoError(t, c.qrdb.err)
}

const qrdbClusterPeersJSON = `{"shards":[{"shard_id":1,"leader_id":2,"peers":[{"replica_id":2,"address":"n2:7000","is_leader":true}]}]}`

// requireClusterMembers checks QRDBCluster returns one client for Membership
// and Rebalance and that Members reads shard 1 through it.
func requireClusterMembers(t *testing.T, c Client) {
	t.Helper()
	cl, err := c.ClusterMgmt().QRDBCluster()
	require.NoError(t, err)
	require.NotNil(t, cl.Membership)
	require.NotNil(t, cl.Rebalance)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	members, err := cl.Membership.Members(ctx, 1)
	require.NoError(t, err)
	require.Len(t, members, 1)
	assert.Equal(t, uint64(2), members[0].ReplicaID)
	assert.True(t, members[0].IsLeader)
}

// Over REST a client with credentials gets the REST transport's cluster
// client, and its requests carry the bearer.
func TestQRDBCluster_RESTWithCredentialsSendsBearer(t *testing.T) {
	var (
		mu   sync.Mutex
		auth []string
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /peers", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(qrdbClusterPeersJSON))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	c, err := NewClient(srv.URL, WithREST(), WithAuthToken("t-1649"), WithInsecurePlaintextCredentials())
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	requireClusterMembers(t, c)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"Bearer t-1649"}, auth)
}

// Over QUIC the REST transport's cluster client runs on HTTP/3 and carries
// the bearer.
func TestQRDBCluster_QUICWithCredentialsSendsBearer(t *testing.T) {
	var (
		mu    sync.Mutex
		auth  string
		proto int
	)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /peers", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth, proto = r.Header.Get("Authorization"), r.ProtoMajor
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(qrdbClusterPeersJSON))
	})
	cert := h3BarrierTestCert(t)
	addr := startUDPOnlyHTTP3Server(t, cert, mux)
	roots := x509.NewCertPool()
	roots.AddCert(cert.Leaf)
	c, err := NewClient(addr,
		WithQUIC(),
		WithTLSConfig(&tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}),
		WithAuthToken("t-1649"),
		WithTimeout(5*time.Second),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	requireClusterMembers(t, c)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, "Bearer t-1649", auth)
	assert.Equal(t, 3, proto, "request protocol major version")
}

// Over MCP a client with credentials gets the MCP transport's cluster
// client: the server refuses every request without the bearer.
func TestQRDBCluster_MCPWithCredentialsSendsToken(t *testing.T) {
	const token = "t-1649"
	srv := mcpserver.NewMCPServer("qrdb-cluster", "1.0.0")
	srv.AddTool(mcpgo.NewTool("qrdb_peers"), func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		return mcpgo.NewToolResultText(`{"Shards":[{"ShardID":1,"LeaderID":2,"Peers":[{"ReplicaID":2,"Address":"n2:7000","IsLeader":true}]}]}`), nil
	})
	h := mcpserver.NewStreamableHTTPServer(srv)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	c, err := NewClient(ts.URL, WithMCP(), WithAuthToken(token), WithInsecurePlaintextCredentials())
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	requireClusterMembers(t, c)
}

// After Close, QRDBCluster returns the closed error qrdbClient gives.
func TestQRDBCluster_AfterClose(t *testing.T) {
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{
		KV:    stubKVService{},
		Admin: stubAdminService{},
	})
	require.NoError(t, c.Close())
	cl, err := c.QRDBCluster()
	require.Error(t, err)
	assert.Nil(t, cl)
	_, want := c.qrdbClient()
	require.Error(t, want)
	assert.Equal(t, want.Error(), err.Error())
}

// On the embedded transport Membership uses the Admin servicer, and Rebalance
// is nil when QRDBEmbeddedServicers carries no Rebalance servicer.
func TestQRDBCluster_EmbeddedHasNoRebalance(t *testing.T) {
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{
		KV:    stubKVService{},
		Admin: stubAdminService{},
	})
	cl, err := c.QRDBCluster()
	require.NoError(t, err)
	assert.NotNil(t, cl.Membership)
	assert.Nil(t, cl.Rebalance)
}
