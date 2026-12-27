//go:build rest && mcp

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

package apimodule

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	qrdbpermission "github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// clusterStatusTenant is a tenant whose operator and administrator are not
// the cluster's.
const clusterStatusTenant = "acme"

// clusterStatusGates returns the permission each transport's gate asks for
// the cluster status and leader verbs, read from what the module registers
// on its host.
func clusterStatusGates(t *testing.T) map[string]qrdbsdk.Permission {
	t.Helper()
	gates := map[string]qrdbsdk.Permission{}

	for _, method := range []string{"ClusterStatus", "GetLeader"} {
		full := "/quicbaas.v1.QuicBaaS/" + method
		gates["gRPC "+method] = qrdbsdk.Permission(fullMethodPermission(full))
	}

	restSrv := newModuleRESTServer(t)
	m := newHTTPModule(t, func() *restapi.Server { return restSrv })
	registrar, recs := newCaptureRegistrar()
	m.RegisterHTTP(registrar)
	for _, rec := range *recs {
		if _, ok := clusterStatusRoutes[rec.pattern]; ok && rec.method == http.MethodGet {
			gates["REST GET "+rec.pattern] = rec.perm
		}
	}

	for _, spec := range mcpapi.ModuleTools() {
		if spec.Name == "quicbaas_cluster_status" || spec.Name == "quicbaas_get_leader" {
			gates["MCP "+spec.Name] = qrdbsdk.Permission(spec.Resource + ":" + spec.Action)
		}
	}
	return gates
}

// clusterStatusRoutes are the REST routes that answer from the cluster status
// or the leader of a shard, with the permission go-qrdb asks for the read
// each ends in.
var clusterStatusRoutes = map[string]qrdbsdk.Permission{
	"/api/v1/cluster/status":           qrdbsdk.PermissionAdminTopology,
	"/api/v1/cluster/leader":           qrdbsdk.PermissionAdminTopology,
	"/api/v1/cluster/leader/{shardID}": qrdbsdk.PermissionAdminShardState,
	"/api/v1/cluster/nodes/":           qrdbsdk.PermissionAdminTopology,
	"/api/v1/cluster/nodes/non-leader": qrdbsdk.PermissionAdminTopology,
	"/api/v1/cluster/shards":           qrdbsdk.PermissionAdminTopology,
}

// TestClusterStatusVerbs_AskThePermissionQRDBAsks: the gate of each verb asks
// the permission go-qrdb asks for the read behind it, so a caller the gate
// admits is not refused one layer below.
func TestClusterStatusVerbs_AskThePermissionQRDBAsks(t *testing.T) {
	want := map[string]qrdbsdk.Permission{
		"gRPC ClusterStatus":          qrdbsdk.PermissionAdminTopology,
		"gRPC GetLeader":              qrdbsdk.PermissionAdminShardState,
		"MCP quicbaas_cluster_status": qrdbsdk.PermissionAdminTopology,
		"MCP quicbaas_get_leader":     qrdbsdk.PermissionAdminShardState,
	}
	for pattern, perm := range clusterStatusRoutes {
		want["REST GET "+pattern] = perm
	}
	assert.Equal(t, want, clusterStatusGates(t))
}

// builtInRoleStore holds one tenant's built-in roles, after the module
// declared QuicBaaS's grants, and a role that names the two permissions
// outright.
type builtInRoleStore struct {
	role.RoleServicer
	byID map[string]*role.Role
}

func (s *builtInRoleStore) ResolvePermissions(_ context.Context, roleIDs []string) ([]qrdbpermission.Permission, error) {
	var out []qrdbpermission.Permission
	for _, id := range roleIDs {
		if r, ok := s.byID[id]; ok {
			out = append(out, r.Permissions...)
		}
	}
	return out, nil
}

// TestClusterStatusVerbs_AreTheSystemAdministrators decides each transport's
// gate with go-qrdb's RBAC authorizer and its own permission scopes. Both
// permissions are cross-tenant: no role of a tenant opens the verbs, not even
// one that names the permissions, and the system administrator does.
func TestClusterStatusVerbs_AreTheSystemAdministrators(t *testing.T) {
	for _, perm := range []qrdbsdk.Permission{qrdbsdk.PermissionAdminTopology, qrdbsdk.PermissionAdminShardState} {
		require.True(t, qrdbpermission.IsCrossScope(perm), "go-qrdb declares %s cross-tenant", perm)
	}
	gates := clusterStatusGates(t)
	require.Len(t, gates, len(clusterStatusRoutes)+4)

	const namesBoth = "names-both"
	allowed := func(tenantID, roleName string, perm qrdbsdk.Permission) error {
		t.Helper()
		roles := append(role.BuiltInRoles(tenantID), role.OwnerRole(tenantID), &role.Role{
			ID: namesBoth, Name: namesBoth, TenantID: tenantID,
			Permissions: []qrdbpermission.Permission{qrdbsdk.PermissionAdminTopology, qrdbsdk.PermissionAdminShardState},
		})
		store := &builtInRoleStore{byID: map[string]*role.Role{}}
		var id string
		for _, r := range roles {
			store.byID[r.ID] = r
			if r.Name == roleName {
				id = r.ID
			}
		}
		require.NotEmpty(t, id, "no %s role", roleName)
		caller := &qrdbsdk.Identity{Subject: roleName, TenantID: tenantID, Roles: []string{id}}
		resource, action, _ := strings.Cut(string(perm), ":")
		return rbac.New(store).Authorize(qrdbsdk.WithIdentity(context.Background(), caller), caller, resource, action)
	}

	for gate, perm := range gates {
		for _, roleName := range []string{qrdbsdk.RoleNameOperator, qrdbsdk.RoleNameAdmin, qrdbsdk.RoleNameOwner, namesBoth} {
			var denied *qrdbsdk.PermissionDeniedError
			assert.ErrorAs(t, allowed(clusterStatusTenant, roleName, perm), &denied,
				"%s: a tenant's %s is refused at the gate", gate, roleName)
		}
		assert.NoError(t, allowed(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameAdmin, perm),
			"%s: the system administrator is admitted", gate)
	}
}

// TestClusterStatusVerbs_AnswerARefusalAsARefusal: what the service reports
// as forbidden reaches the caller as 403 over REST and PermissionDenied over
// gRPC, and a Raft failure stays a server fault.
func TestClusterStatusVerbs_AnswerARefusalAsARefusal(t *testing.T) {
	for name, tc := range map[string]struct {
		code     errors.ErrorCode
		cause    error
		rest     int
		grpcCode codes.Code
	}{
		"refused": {errors.ErrForbidden, &qrdbsdk.PermissionDeniedError{}, http.StatusForbidden, codes.PermissionDenied},
		"raft":    {errors.ErrRaft, context.DeadlineExceeded, http.StatusServiceUnavailable, codes.Internal},
	} {
		t.Run(name, func(t *testing.T) {
			failure := &errors.QBError{Code: tc.code, Op: "service.Cluster", Err: tc.cause}
			svc := testutil.NewMockQuicBaaS()
			svc.On("ClusterStatus", mock.Anything, mock.Anything).Return(nil, failure)
			svc.On("GetLeader", mock.Anything, mock.Anything).Return(nil, failure)

			restSrv, err := restapi.NewServer(svc, restapi.DefaultConfig(), newTestLogger(t))
			require.NoError(t, err)
			for path, h := range map[string]http.HandlerFunc{
				"/api/v1/cluster/status": restSrv.HandleClusterStatus,
				"/api/v1/cluster/leader": restSrv.HandleGetClusterLeader,
			} {
				rec := httptest.NewRecorder()
				h(rec, httptest.NewRequest(http.MethodGet, path, nil))
				assert.Equal(t, tc.rest, rec.Code, path)
			}

			grpcSrv, err := grpcapi.NewServer(svc, newTestLogger(t), 1, "test")
			require.NoError(t, err)
			_, err = grpcSrv.ClusterStatus(context.Background(), &pb.ClusterStatusRequest{})
			assert.Equal(t, tc.grpcCode, status.Code(err), "ClusterStatus")
			_, err = grpcSrv.GetLeader(context.Background(), &pb.GetLeaderRequest{ShardId: 1})
			assert.Equal(t, tc.grpcCode, status.Code(err), "GetLeader")
		})
	}
}
