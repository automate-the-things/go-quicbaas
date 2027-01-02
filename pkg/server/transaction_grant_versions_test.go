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

package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// scopeOnlyValidator approves every token and returns scopes as its verified
// scp, so the gate's decision rests on go-qrdb's authorizer alone.
type scopeOnlyValidator struct{ scopes []string }

var _ grpcapi.GRPCValidatorAuthorizer = (*scopeOnlyValidator)(nil)

func (v *scopeOnlyValidator) Authorize(context.Context, string, string, string, string, string) (*platformtoken.AuthorizedContext, error) {
	return &platformtoken.AuthorizedContext{Subject: "app-1", TenantID: "acme", Scopes: v.scopes}, nil
}

// TestGRPCTransaction_ExecuteGrantAloneReportsVersions drives Transaction
// through the gRPC gate, go-qrdb's real authorizer and a real node as a caller
// whose only permission is transaction:execute, the one the verb declares.
// Each committed put must report the key's stored version: the read behind it
// must need no permission the caller does not hold.
func TestGRPCTransaction_ExecuteGrantAloneReportsVersions(t *testing.T) {
	s := withTempServer(t)
	// The test config turns authorization off, and the node follows it. With it
	// off, a read behind the verb that needed more than the grant would pass.
	s.config.Security.RequireAuthz = true
	require.NoError(t, s.initStandaloneQRDBNode())
	t.Cleanup(func() { assert.NoError(t, s.stopQRDBNode()) })
	s.qrdbClient = newNodeBackedShardedClient(s.qrdbNode)
	require.NotNil(t, s.capturedNodeAuthorizer(), "the gate must decide with the node's own authorizer")

	svc, err := service.NewServiceBuilder().
		WithLogger(logger.NewAdapter(s.logger)).
		WithConfig(&service.ServiceConfig{NodeID: 1, Version: "test", Shards: []uint64{qbshards.PlatformShardID}}).
		WithQRDBClient(s.qrdbClient).
		Build()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, svc.Close()) })
	api, err := grpcapi.NewServer(svc, s.logger, 1, "test")
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(metadata.NewIncomingContext(context.Background(),
		metadata.Pairs("authorization", "Bearer tok-app")), 30*time.Second)
	defer cancel()
	gate := func(scope, method string, handler ggrpc.UnaryHandler) (interface{}, error) {
		unary := grpcapi.UnaryAuthorizationInterceptor(&scopeOnlyValidator{scopes: []string{scope}},
			grpcapi.WithRBACAuthorizer(&qrdbGRPCRBACAuthorizer{server: s}))
		return unary(ctx, nil, &ggrpc.UnaryServerInfo{FullMethod: method}, handler)
	}
	const (
		execute  = "transaction:execute"
		txMethod = "/quicbaas.v1.QuicBaaS/Transaction"
	)
	// put writes user 1 when it is at version current, 0 meaning absent.
	put := func(scope string, current uint64) (*pb.TransactionResponse, error) {
		compare := &pb.CompareCondition{
			EntityType: "user", Id: 1, Version: current,
			Target:   pb.CompareTarget_COMPARE_TARGET_VERSION,
			Operator: pb.CompareOperator_COMPARE_OPERATOR_EQUAL,
		}
		if current == 0 {
			compare = &pb.CompareCondition{
				EntityType: "user", Id: 1,
				Target:   pb.CompareTarget_COMPARE_TARGET_EXISTS,
				Operator: pb.CompareOperator_COMPARE_OPERATOR_NOT_EQUAL,
			}
		}
		out, err := gate(scope, txMethod, func(ctx context.Context, _ interface{}) (interface{}, error) {
			return api.Transaction(ctx, &pb.TransactionRequest{
				Compare: []*pb.CompareCondition{compare},
				Success: []*pb.TransactionOp{{
					OpType: pb.TransactionOpType_TRANSACTION_OP_TYPE_PUT, EntityType: "user", Id: 1, Data: []byte(`{"n":1}`),
				}},
			})
		})
		if err != nil {
			return nil, err
		}
		return out.(*pb.TransactionResponse), nil
	}

	// The grant is really that narrow: the read and MVCC verbs are refused.
	for _, method := range []string{"/quicbaas.v1.QuicBaaS/Get", "/qrdb.v1.QRDBService/GetAtRevision"} {
		_, err := gate(execute, method, func(context.Context, interface{}) (interface{}, error) {
			t.Errorf("%s was reached with %s alone", method, execute)
			return nil, nil
		})
		assert.Equal(t, codes.PermissionDenied, status.Code(err), "%s: %v", method, err)
	}
	_, err = put("kv:get", 0)
	require.Equal(t, codes.PermissionDenied, status.Code(err), "a caller without %s is refused: %v", execute, err)

	for current := uint64(0); current < 3; current++ {
		resp, err := put(execute, current)
		require.NoError(t, err)
		require.True(t, resp.Succeeded, "user 1 is at version %d, as the last reply reported", current)
		require.Len(t, resp.Responses, 1)
		assert.Empty(t, resp.Responses[0].Error)
		assert.Equal(t, current+1, resp.Responses[0].Version)
		assert.NotZero(t, resp.Revision)
	}
}
