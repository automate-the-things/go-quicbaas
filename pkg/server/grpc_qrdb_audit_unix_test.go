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

package server

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-qrdb/pkg/api/grpc/proto/qrdbv1"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestRegisterQRDBService_ServesAuditQueryOverUnix covers three things on a
// bare gRPC server over a Unix socket: registerQRDBService registers go-qrdb's
// qrdb.v1.AuditService, a query given a bound tenant is confined to that
// tenant's events, and a nil node sink is answered Unavailable.
//
// The bindTenant interceptor stands in for tenant binding only; it does not
// exercise authentication or authorization, and the server runs without TLS.
// The production socket's authentication, authorization and audit decision
// records are covered by TestNodeUnixSocket_CallWritesAuditDecision_TT, and
// tenant confinement through the production chain by
// TestNodeUnixSocket_AuditQueryConfinedToCallerTenant_TT.
func TestRegisterQRDBService_ServesAuditQueryOverUnix(t *testing.T) {
	srv := withTempServer(t)
	sink := qrdbsdk.NewAuditRingBuffer(16)
	srv.setQRDBAuditSink(sink)
	ctx := context.Background()
	now := time.Now().UTC()
	require.NoError(t, sink.Emit(ctx, qrdbsdk.NodeAuditEvent{
		Timestamp: now, Actor: "alice", TenantID: "tenant-a",
		Resource: "kv", Action: "put", Outcome: "success",
	}))
	require.NoError(t, sink.Emit(ctx, qrdbsdk.NodeAuditEvent{
		Timestamp: now, Actor: "bob", TenantID: "tenant-b",
		Resource: "kv", Action: "put", Outcome: "success",
	}))

	bindTenant := func(ctx context.Context, req any, _ *ggrpc.UnaryServerInfo, handler ggrpc.UnaryHandler) (any, error) {
		return handler(tenantctx.WithTenant(ctx, "tenant-a"), req)
	}
	gs := ggrpc.NewServer(ggrpc.UnaryInterceptor(bindTenant))
	srv.registerQRDBService(gs)

	path := filepath.Join(shortSocketDir(t), "a.sock")
	lis, err := net.Listen("unix", path)
	require.NoError(t, err)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)

	conn, err := ggrpc.NewClient("unix://"+path, ggrpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	client := qrdbv1.NewAuditServiceClient(conn)

	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := client.Query(qctx, &qrdbv1.AuditQueryRequest{})
	require.NoError(t, err, "the Unix socket must serve qrdb.v1.AuditService/Query")
	require.Len(t, resp.GetEvents(), 1, "the query must be confined to the caller's tenant")
	assert.Equal(t, "tenant-a", resp.GetEvents()[0].GetTenantId())

	assert.Contains(t, gs.GetServiceInfo(), "qrdb.v1.AuditService",
		"registerQRDBService must register go-qrdb's audit query service")

	t.Run("nil sink is unavailable, not unimplemented", func(t *testing.T) {
		srv.setQRDBAuditSink(nil)
		t.Cleanup(func() { srv.setQRDBAuditSink(sink) })
		_, err := client.Query(qctx, &qrdbv1.AuditQueryRequest{})
		require.Error(t, err, "a query with no node sink must fail")
		code := status.Code(err)
		assert.NotEqual(t, codes.OK, code)
		assert.NotEqual(t, codes.Unimplemented, code,
			"the service stays registered while the node sink is absent")
		assert.Equal(t, codes.Unavailable, code,
			"an absent node sink is a retryable unavailability")
		t.Logf("nil-sink status code: %s", code)
	})
}
