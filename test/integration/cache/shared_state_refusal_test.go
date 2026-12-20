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

//go:build integration && quic

package cache

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// sharedStateRoutes are the REST routes that change process-wide cache and
// embedding-provider state every tenant shares (#3156). Each requires
// shared_state:write, which qrdb scopes cross-tenant.
var sharedStateRoutes = []struct{ method, path, body string }{
	{http.MethodPost, "/api/v1/cache/clear", `{"type":"all"}`},
	{http.MethodPut, "/api/v1/cache/config", `{}`},
	{http.MethodDelete, "/api/v1/embedding/cache", ``},
	{http.MethodPut, "/api/v1/embedding/providers/default", `{"provider":"none"}`},
	{http.MethodPut, "/api/v1/embedding/providers/none/status", `{"enabled":false}`},
}

// TestSharedState_TenantAdminRefused drives each shared-state REST route as
// a tenant's Admin, which holds admin:capabilities, and asserts 403: a tenant
// administrator cannot change state another tenant sees (#3156).
// TestSharedState_TenantAdminRefused drives each shared-state REST route as
// a tenant's Admin, which holds admin:capabilities, and asserts 403: a tenant
// administrator cannot change state another tenant sees (#3156).
func TestSharedState_TenantAdminRefused(t *testing.T) {
	assertSharedStateRoutesRefused(t, helpers.NewTenantHTTPClient(t, 30*time.Second), "tenant Admin")
}

// TestSharedState_SystemAdminOnlyRefused drives each shared-state REST route
// as a system-tenant user bound to the Admin role alone and asserts 403: the
// cross-tenant scope of the system tenant is not enough, shared_state:write
// is the Security Officer's (#3156, SPEC multi-tenancy row).
func TestSharedState_SystemAdminOnlyRefused(t *testing.T) {
	assertSharedStateRoutesRefused(t, helpers.NewSystemAdminOnlyHTTPClient(t, 30*time.Second), "system Admin-only")
}

// assertSharedStateRoutesRefused drives every sharedStateRoutes entry with
// client and asserts each answers 403.
func assertSharedStateRoutesRefused(t *testing.T, client *http.Client, who string) {
	t.Helper()
	endpoint := getRESTEndpoint()
	for _, r := range sharedStateRoutes {
		t.Run(r.method+" "+r.path, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			var body io.Reader
			if r.body != "" {
				body = strings.NewReader(r.body)
			}
			req, err := http.NewRequestWithContext(ctx, r.method, endpoint+r.path, body)
			require.NoError(t, err)
			if r.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			resp, err := client.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			msg, _ := io.ReadAll(resp.Body)
			assert.Equal(t, http.StatusForbidden, resp.StatusCode,
				"%s on %s %s: %s", who, r.method, r.path, msg)
		})
	}
}

// TestSharedState_TenantAdminRefusedGRPC drives the cache-changing RPCs as a
// tenant's Admin and asserts PermissionDenied (#3156).
// TestSharedState_TenantAdminRefusedGRPC drives the cache-changing RPCs as a
// tenant's Admin and asserts PermissionDenied (#3156).
func TestSharedState_TenantAdminRefusedGRPC(t *testing.T) {
	assertSharedStateRPCsRefused(t, helpers.TenantGRPCCredentials(t), "tenant Admin")
}

// TestSharedState_SystemAdminOnlyRefusedGRPC drives the cache-changing RPCs
// as a system-tenant user bound to the Admin role alone and asserts
// PermissionDenied (#3156).
func TestSharedState_SystemAdminOnlyRefusedGRPC(t *testing.T) {
	assertSharedStateRPCsRefused(t, helpers.SystemAdminOnlyGRPCCredentials(t), "system Admin-only")
}

// assertSharedStateRPCsRefused calls ClearCache and UpdateCacheConfig with
// creds and asserts each is PermissionDenied.
func assertSharedStateRPCsRefused(t *testing.T, creds credentials.PerRPCCredentials, who string) {
	t.Helper()
	endpoints := helpers.GetClusterEndpoints()
	require.NotEmpty(t, endpoints, "no gRPC endpoints available")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := helpers.SetupGRPCConnectionToEndpoint(t, ctx, endpoints[0], grpc.WithPerRPCCredentials(creds))
	require.NoError(t, err)
	defer conn.Close()
	client := proto.NewQuicBaaSClient(conn)

	_, err = client.ClearCache(ctx, &proto.ClearCacheRequest{})
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "ClearCache as %s: %v", who, err)

	_, err = client.UpdateCacheConfig(ctx, &proto.UpdateCacheConfigRequest{})
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "UpdateCacheConfig as %s: %v", who, err)
}
