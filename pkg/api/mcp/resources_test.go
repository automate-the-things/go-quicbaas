//go:build mcp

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

package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// resourceTestService is a service double that also serves IAM.
type resourceTestService struct {
	*mockService
	iamSvc service.IAMService
}

func (s *resourceTestService) IAM() service.IAMService { return s.iamSvc }

// newResourceTestServer builds a server whose answers are the same on every
// call, so a resource and its tool can be compared.
func newResourceTestServer(t *testing.T) (*Server, *mockService, *mockIAMService) {
	t.Helper()
	svc := &mockService{
		clusterStatusFunc: func(context.Context, *service.ClusterStatusRequest) (*service.ClusterStatusResponse, error) {
			return &service.ClusterStatusResponse{ClusterID: "c1", Nodes: []*service.NodeInfo{{NodeID: 7}}}, nil
		},
	}
	iamSvc := &mockIAMService{
		listUsersFunc: func(context.Context, *service.IAMListUsersRequest) (*service.IAMListUsersResponse, error) {
			return &service.IAMListUsersResponse{TotalCount: 3}, nil
		},
		listRolesFunc: func(context.Context, *service.IAMListRolesRequest) (*service.IAMListRolesResponse, error) {
			return &service.IAMListRolesResponse{TotalCount: 5}, nil
		},
	}
	return NewServer(&resourceTestService{mockService: svc, iamSvc: iamSvc}, nil, nil), svc, iamSvc
}

// TestResources_EveryAddressNamesATool checks the table against the full
// registry: each address names a tool that is served, with that tool's
// permission, and only health is public.
func TestResources_EveryAddressNamesATool(t *testing.T) {
	t.Parallel()
	srv := newModuleSupportMCPServer(t)
	registry := make(map[string]struct{})
	for _, def := range srv.tools.ListTools() {
		registry[def.Name] = struct{}{}
	}

	specs, err := ModuleResources()
	require.NoError(t, err)

	for _, spec := range specs {
		assert.Contains(t, registry, spec.Tool, spec.Address)
		assert.NotEmpty(t, spec.Name, spec.Address)
		assert.NotEmpty(t, spec.Description, spec.Address)
		assert.Equal(t, "application/json", spec.MIMEType, spec.Address)
		if spec.Address == "quicbaas://health" {
			assert.True(t, spec.Public)
			assert.True(t, IsPublicTool(spec.Tool))
			continue
		}
		assert.False(t, spec.Public, spec.Address)
		resource, action, ok := getToolQRDBPermission(spec.Tool)
		require.True(t, ok, spec.Address)
		assert.NotEmpty(t, resource, spec.Address)
		assert.NotEmpty(t, action, spec.Address)
		assert.Equal(t, resource, spec.Resource, spec.Address)
		assert.Equal(t, action, spec.Action, spec.Address)
	}
	_, err = resourceSpecs([]resourceEntry{{address: "quicbaas://x", tool: "no_such_tool"}})
	var missing *resourcePermissionError
	require.ErrorAs(t, err, &missing)
	assert.Contains(t, err.Error(), "no_such_tool")
}

// TestResources_ReadReturnsWhatTheToolReturns reads each address and calls its
// tool directly; both give the same result, and a tool's error is returned as
// it is.
func TestResources_ReadReturnsWhatTheToolReturns(t *testing.T) {
	t.Parallel()
	srv, svc, _ := newResourceTestServer(t)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	tests := []struct {
		address string
		tool    string
		args    map[string]interface{}
	}{
		{"quicbaas://cluster/status", "quicbaas_cluster_status", nil},
		{"quicbaas://cache/stats", "quicbaas_cache_stats", nil},
		{"quicbaas://health", "qrdb_health", nil},
		{"quicbaas://backups", "quicbaas_backup_list", nil},
		{"quicbaas://users", "quicbaas_iam_user_list", map[string]interface{}{"tenant_id": "acme"}},
		{"quicbaas://roles", "quicbaas_iam_role_list", map[string]interface{}{"tenant_id": "acme"}},
		{"quicbaas://entities/order", "quicbaas_kv_list", map[string]interface{}{"entityType": "order"}},
		{"quicbaas://entities/order/42", "quicbaas_kv_get", map[string]interface{}{"entityType": "order", "id": "42"}},
	}
	// The addresses with a view are read in tests of their own.
	views := 0
	for _, entry := range resourceTable {
		if entry.view != nil {
			views++
		}
	}
	require.Len(t, tests, len(resourceTable)-views)
	for _, tc := range tests {
		want, err := srv.InvokeTool(ctx, tc.tool, tc.args)
		require.NoError(t, err, tc.address)
		require.NotEmpty(t, want, tc.address)

		got, err := srv.ReadResource(ctx, tc.address)

		require.NoError(t, err, tc.address)
		assert.Equal(t, &ResourceContent{Address: tc.address, MIMEType: "application/json", Result: want}, got)
	}

	svc.getCacheStatsFunc = func(context.Context, *service.GetCacheStatsRequest) (*service.GetCacheStatsResponse, error) {
		return nil, assert.AnError
	}
	got, err := srv.ReadResource(ctx, "quicbaas://cache/stats")
	require.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, got)
}

// TestResources_TemplateReadsOneEntity checks that each variable is decoded
// once and reaches the service as the type and id asked for.
func TestResources_TemplateReadsOneEntity(t *testing.T) {
	t.Parallel()
	tests := []struct {
		address    string
		entityType string
		id         uint64
	}{
		{"quicbaas://entities/order/42", "order", 42},
		{"quicbaas://entities/order/%34%32", "order", 42},
		{"quicbaas://entities/line%20item/9007199254740993", "line item", 9007199254740993},
		{"quicbaas://entities/a%252Fb/1", "a%2Fb", 1},
	}
	for _, tc := range tests {
		srv, svc, _ := newResourceTestServer(t)
		var got *service.GetRequest
		svc.getFunc = func(_ context.Context, req *service.GetRequest) (*service.GetResponse, error) {
			got = req
			return &service.GetResponse{ID: req.ID, Data: []byte(`{"a":1}`), Found: true}, nil
		}

		content, err := srv.ReadResource(context.Background(), tc.address)

		require.NoError(t, err, tc.address)
		require.NotNil(t, got, tc.address)
		assert.Equal(t, tc.entityType, got.EntityType, tc.address)
		assert.Equal(t, tc.id, got.ID, tc.address)
		assert.Equal(t, tc.address, content.Address)
	}
}

// TestResources_UnknownAddressNotFound: every address outside the table gives
// the one typed error, and no tool is called.
func TestResources_UnknownAddressNotFound(t *testing.T) {
	t.Parallel()
	srv, svc, _ := newResourceTestServer(t)
	svc.getFunc = func(context.Context, *service.GetRequest) (*service.GetResponse, error) {
		t.Error("a refused address reached the service")
		return nil, assert.AnError
	}
	svc.listFunc = func(_ context.Context, _ *service.ListRequest, stream chan<- *service.ListResponse) error {
		t.Error("a refused address reached the service")
		close(stream)
		return assert.AnError
	}

	for _, address := range []string{
		"",
		"quicbaas://",
		"quicbaas://unknown",
		"quicbaas://cluster",
		"quicbaas://users/",
		"quicbaas://users/1",
		"quicbaas://user%73",
		"quicbaas://health?x=1",
		"quicbaas://health#x",
		"quicbaas://entities",
		"quicbaas://entities/",
		"quicbaas://entities//1",
		"quicbaas://entities/order/",
		"quicbaas://entities/order/1/2",
		"quicbaas://entities/order/1/",
		"quicbaas://entities/order/1?x=1",
		"quicbaas://entities/order/1?",
		"quicbaas://entities/order/1#x",
		"quicbaas://entities/order%2Fx/1",
		"quicbaas://entities/order/1%2f2",
		"quicbaas://entities/order/%zz",
		"https://entities/order/1",
		"other://health",
		"/entities/order/1",
	} {
		content, err := srv.ReadResource(context.Background(), address)

		require.ErrorIs(t, err, ResourceNotFoundError{}, address)
		assert.Equal(t, "mcp: resource not found", err.Error(), address)
		assert.Equal(t, mcptransport.MCPResourceNotFound, toolErrorCode(err), address)
		assert.Nil(t, content, address)
	}
}

// TestResources_HandlerGetsTheCallersContext: the handler runs on the caller's
// context, with the caller's identity and tenant, so a caller reads its own
// tenant and a caller without one is refused.
func TestResources_HandlerGetsTheCallersContext(t *testing.T) {
	t.Parallel()
	type markerKey struct{}

	for _, tenantID := range []string{"acme", "globex"} {
		srv, svc, iamSvc := newResourceTestServer(t)
		identity := &qrdbsdk.Identity{TenantID: tenantID}
		ctx := qrdbsdk.WithIdentity(context.WithValue(context.Background(), markerKey{}, tenantID), identity)

		calls := 0
		check := func(got context.Context) {
			calls++
			assert.Equal(t, tenantID, got.Value(markerKey{}))
			assert.Same(t, identity, qrdbsdk.IdentityFromContext(got))
			tenant, err := tenantctx.FromContext(got, "test")
			require.NoError(t, err)
			assert.Equal(t, tenantID, tenant)
		}
		svc.getFunc = func(got context.Context, req *service.GetRequest) (*service.GetResponse, error) {
			check(got)
			return &service.GetResponse{ID: req.ID, Found: true}, nil
		}
		iamSvc.listUsersFunc = func(got context.Context, req *service.IAMListUsersRequest) (*service.IAMListUsersResponse, error) {
			check(got)
			assert.Equal(t, tenantID, req.TenantID)
			return &service.IAMListUsersResponse{}, nil
		}
		iamSvc.listRolesFunc = func(got context.Context, req *service.IAMListRolesRequest) (*service.IAMListRolesResponse, error) {
			check(got)
			assert.Equal(t, tenantID, req.TenantID)
			return &service.IAMListRolesResponse{}, nil
		}

		for _, address := range []string{"quicbaas://users", "quicbaas://roles", "quicbaas://entities/order/1"} {
			_, err := srv.ReadResource(ctx, address)
			require.NoError(t, err, address)
		}
		assert.Equal(t, 3, calls)

		_, err := srv.ReadResource(context.Background(), "quicbaas://users")
		var unbound *tenantctx.MissingTenantError
		require.ErrorAs(t, err, &unbound)
		assert.Equal(t, 3, calls)
	}
}

// TestResources_TableHoldsTheElevenAddresses: the table is the eleven
// addresses of the SPEC row and no other.
func TestResources_TableHoldsTheElevenAddresses(t *testing.T) {
	t.Parallel()
	specs, err := ModuleResources()
	require.NoError(t, err)

	addresses := make([]string, 0, len(specs))
	for _, spec := range specs {
		addresses = append(addresses, spec.Address)
	}
	assert.ElementsMatch(t, []string{
		"quicbaas://cluster/status",
		"quicbaas://cluster/nodes",
		"quicbaas://cluster/shards",
		"quicbaas://metrics/summary",
		"quicbaas://cache/stats",
		"quicbaas://health",
		"quicbaas://backups",
		"quicbaas://users",
		"quicbaas://roles",
		"quicbaas://entities/{type}",
		"quicbaas://entities/{type}/{id}",
	}, addresses)
}

// TestResources_NodesAndShardsAreThoseOfTheClusterStatus: each address gives
// its part of the cluster status and nothing else of it, a cluster without
// shards has an empty part, and the tool's error is returned as it is.
func TestResources_NodesAndShardsAreThoseOfTheClusterStatus(t *testing.T) {
	t.Parallel()
	srv, svc, _ := newResourceTestServer(t)
	status := &service.ClusterStatusResponse{
		ClusterID: "c1",
		Nodes:     []*service.NodeInfo{{NodeID: 7, Address: "n7"}, {NodeID: 9007199254740993}},
		Shards:    []*service.ShardInfo{{ShardID: 3, LeaderID: 7}},
	}
	svc.clusterStatusFunc = func(context.Context, *service.ClusterStatusRequest) (*service.ClusterStatusResponse, error) {
		return status, nil
	}
	whole, err := srv.InvokeTool(context.Background(), "quicbaas_cluster_status", nil)
	require.NoError(t, err)
	fields, ok := whole.(map[string]interface{})
	require.True(t, ok)
	require.Len(t, fields["nodes"], 2)
	require.Len(t, fields["shards"], 1)

	for address, part := range map[string]string{
		"quicbaas://cluster/nodes":  "nodes",
		"quicbaas://cluster/shards": "shards",
	} {
		got, err := srv.ReadResource(context.Background(), address)

		require.NoError(t, err, address)
		assert.Equal(t, &ResourceContent{
			Address:  address,
			MIMEType: "application/json",
			Result:   map[string]interface{}{part: fields[part]},
		}, got)
	}

	status = &service.ClusterStatusResponse{ClusterID: "c1"}
	got, err := srv.ReadResource(context.Background(), "quicbaas://cluster/shards")
	require.NoError(t, err)
	assert.Equal(t, map[string]interface{}{"shards": []interface{}{}}, got.Result)

	svc.clusterStatusFunc = func(context.Context, *service.ClusterStatusRequest) (*service.ClusterStatusResponse, error) {
		return nil, assert.AnError
	}
	for _, address := range []string{"quicbaas://cluster/nodes", "quicbaas://cluster/shards"} {
		got, err := srv.ReadResource(context.Background(), address)
		require.ErrorIs(t, err, assert.AnError, address)
		assert.Nil(t, got, address)
	}
}

// TestResources_ViewRefusesAnUnexpectedResult: a tool result without the part
// asked for is an error, never an empty answer.
func TestResources_ViewRefusesAnUnexpectedResult(t *testing.T) {
	t.Parallel()
	for _, result := range []interface{}{nil, "text", map[string]interface{}{"shards": nil}} {
		got, err := clusterStatusPart("nodes")(context.Background(), nil, result)

		var missing *resourcePartError
		require.ErrorAs(t, err, &missing)
		assert.Contains(t, err.Error(), "nodes")
		assert.Nil(t, got)
	}
}

// TestResources_MetricsSummary: the summary is what the cache statistics and
// the health tools return, and the error of either is returned as it is.
func TestResources_MetricsSummary(t *testing.T) {
	t.Parallel()
	const address = "quicbaas://metrics/summary"
	srv, svc, _ := newResourceTestServer(t)
	svc.getCacheStatsFunc = func(context.Context, *service.GetCacheStatsRequest) (*service.GetCacheStatsResponse, error) {
		return &service.GetCacheStatsResponse{Hits: 11, Misses: 4}, nil
	}
	svc.healthFunc = func(context.Context, *service.HealthRequest) (*service.HealthResponse, error) {
		return &service.HealthResponse{NodeID: 7, Version: "v1"}, nil
	}
	cache, err := srv.InvokeTool(context.Background(), "quicbaas_cache_stats", nil)
	require.NoError(t, err)
	health, err := srv.InvokeTool(context.Background(), "qrdb_health", nil)
	require.NoError(t, err)

	got, err := srv.ReadResource(context.Background(), address)

	require.NoError(t, err)
	assert.Equal(t, &ResourceContent{
		Address:  address,
		MIMEType: "application/json",
		Result:   map[string]interface{}{"cache": cache, "health": health},
	}, got)

	svc.healthFunc = func(context.Context, *service.HealthRequest) (*service.HealthResponse, error) {
		return nil, assert.AnError
	}
	got, err = srv.ReadResource(context.Background(), address)
	require.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, got)

	svc.getCacheStatsFunc = func(context.Context, *service.GetCacheStatsRequest) (*service.GetCacheStatsResponse, error) {
		return nil, assert.AnError
	}
	svc.healthFunc = func(context.Context, *service.HealthRequest) (*service.HealthResponse, error) {
		t.Error("the health was read after the cache statistics were refused")
		return nil, nil
	}
	got, err = srv.ReadResource(context.Background(), address)
	require.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, got)
}

// TestResources_NodesShardsAndMetricsNeedTheirPermission: the three addresses
// carry the permission of the tool that reads the object, and none is public,
// although the metrics summary holds the public health.
func TestResources_NodesShardsAndMetricsNeedTheirPermission(t *testing.T) {
	t.Parallel()
	specs, err := ModuleResources()
	require.NoError(t, err)
	byAddress := make(map[string]ResourceSpec, len(specs))
	for _, spec := range specs {
		byAddress[spec.Address] = spec
	}

	for address, tool := range map[string]string{
		"quicbaas://cluster/nodes":   "quicbaas_cluster_status",
		"quicbaas://cluster/shards":  "quicbaas_cluster_status",
		"quicbaas://metrics/summary": "quicbaas_cache_stats",
	} {
		spec, ok := byAddress[address]
		require.True(t, ok, address)
		resource, action, ok := getToolQRDBPermission(tool)
		require.True(t, ok, tool)
		assert.Equal(t, tool, spec.Tool, address)
		assert.Equal(t, resource, spec.Resource, address)
		assert.Equal(t, action, spec.Action, address)
		assert.False(t, spec.Public, address)
		assert.False(t, spec.Template, address)
	}
}
