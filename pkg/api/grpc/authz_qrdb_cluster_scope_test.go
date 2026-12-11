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

package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// qrdbClusterMethodPermissions are the qrdb.v1 cluster membership and
// rebalance RPCs the SDK's QRDBCluster clients call, with go-qrdb's own
// permission for each.
var qrdbClusterMethodPermissions = map[string]string{
	"/qrdb.v1.QRDBService/Peers":                       "admin:peers",
	"/qrdb.v1.QRDBService/AddMember":                   "admin:add_member",
	"/qrdb.v1.QRDBService/RemoveMember":                "admin:remove_member",
	"/qrdb.v1.QRDBService/GetShardState":               "admin:shard_state",
	"/qrdb.v1.QRDBService/RebalanceGetShardStats":      "rebalance:stats",
	"/qrdb.v1.QRDBService/RebalanceCreatePlan":         "rebalance:plan",
	"/qrdb.v1.QRDBService/RebalanceExecute":            "rebalance:execute",
	"/qrdb.v1.QRDBService/RebalanceGetImbalanceReport": "rebalance:report",
}

// qrdbClusterPeersMethod is the one cluster RPC go-qrdb leaves tenant
// scoped: listing peers is not a cluster-admin cross-tenant permission.
const qrdbClusterPeersMethod = "/qrdb.v1.QRDBService/Peers"

func callThroughInterceptor(t *testing.T, tenantID, method string) (bool, error) {
	t.Helper()
	interceptor := UnaryAuthorizationInterceptor(&tenantTokenAuthorizer{token: "good", tenantID: tenantID}, WithRBACAuthorizer(allowRBAC{}))
	called := false
	_, err := interceptor(ctxWithBearer("good"), nil,
		&grpc.UnaryServerInfo{FullMethod: method},
		func(context.Context, interface{}) (interface{}, error) { called = true; return "ok", nil })
	return called, err
}

func TestQRDBClusterMethods_MapGoQRDBPermissions(t *testing.T) {
	for method, want := range qrdbClusterMethodPermissions {
		resource, action, ok := grpcResourceAndAction(method)
		require.True(t, ok, "%s must be mapped", method)
		assert.Equal(t, want, resource+":"+action, "%s permission", method)
		assert.Equal(t, method != qrdbClusterPeersMethod, isSystemTenantOnlyGRPCMethod(method),
			"%s system-tenant only must match go-qrdb's cluster-admin cross scope", method)
	}
}

func TestQRDBClusterRPCs_RefuseNonSystemTenantToken(t *testing.T) {
	for method := range qrdbClusterMethodPermissions {
		if method == qrdbClusterPeersMethod {
			continue
		}
		t.Run(method, func(t *testing.T) {
			called, err := callThroughInterceptor(t, "acme", method)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Contains(t, status.Convert(err).Message(), "system tenant")
			assert.False(t, called, "handler must not run for a non-system tenant")
		})
	}
}

func TestQRDBClusterRPCs_AdmitSystemTenantToken(t *testing.T) {
	for method := range qrdbClusterMethodPermissions {
		t.Run(method, func(t *testing.T) {
			called, err := callThroughInterceptor(t, qrdbsdk.SystemTenantID, method)
			require.NoError(t, err)
			assert.True(t, called, "handler must run for the system tenant")
		})
	}
}

func TestQRDBClusterPeers_AdmitsTenantToken(t *testing.T) {
	called, err := callThroughInterceptor(t, "acme", qrdbClusterPeersMethod)
	require.NoError(t, err)
	assert.True(t, called, "Peers is tenant scoped in go-qrdb and must run for a tenant")
}
