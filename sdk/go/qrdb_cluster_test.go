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

package quicbaas

import (
	"context"
	"net"
	"path/filepath"
	"sync"
	"testing"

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

// Over REST go-qrdb's cluster clients send no credentials, so a client with a
// token gets Unimplemented and the qrdb client is never built.
func TestQRDBCluster_RESTWithCredentialsRefused(t *testing.T) {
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
