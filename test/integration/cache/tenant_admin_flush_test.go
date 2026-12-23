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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/api/proto"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// tenantAdminFlushEntityType is the KV entity type the test writes to
// populate the response cache.
const tenantAdminFlushEntityType = "cache_flush_denied"

// TestTenantAdmin_CannotFlushTheSharedCache attempts the cache flush as a
// tenant Admin on REST, gRPC and MCP. The response cache is one store every
// tenant shares, so the flush needs shared_state:manage, which only the
// Security Officer holds (#1656): each attempt is refused as a permission
// denial and the populated cache keeps its entry.
func TestTenantAdmin_CannotFlushTheSharedCache(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	rest := &restProtocolClient{}
	require.NoError(t, rest.Setup(t, ctx), "REST protocol must be available")
	t.Cleanup(func() { _ = rest.Teardown(t) })

	// A KV write fills the node's response cache. The Admin role grants no
	// KV verb, so the tenant operator writes it.
	key := fmt.Sprintf("flush-denied-%d", time.Now().UnixNano())
	putOperatorKV(t, ctx, rest.endpoint, key, `{"cached":true}`)
	populated, err := rest.GetStats(ctx)
	require.NoError(t, err)
	require.True(t, populated.Enabled, "the response cache must be enabled for this test")
	require.GreaterOrEqual(t, populated.L1Size, int32(1), "the tenant's KV write must populate the cache")

	assertKept := func(t *testing.T) {
		t.Helper()
		stats, err := rest.GetStats(ctx)
		require.NoError(t, err)
		require.GreaterOrEqual(t, stats.L1Size, populated.L1Size,
			"a refused flush must leave the populated cache as it was")
	}

	t.Run("REST", func(t *testing.T) {
		body, err := json.Marshal(map[string]string{"type": "all"})
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, rest.endpoint+"/api/v1/cache/clear", bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")

		resp, err := rest.client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		respBody, _ := io.ReadAll(resp.Body)
		require.Equal(t, http.StatusForbidden, resp.StatusCode,
			"a tenant Admin's flush must be refused: %s", respBody)
		assertKept(t)
	})

	t.Run("gRPC", func(t *testing.T) {
		endpoints := helpers.GetClusterEndpoints()
		require.NotEmpty(t, endpoints, "no gRPC endpoint configured")
		conn, err := helpers.SetupGRPCConnectionToEndpoint(t, ctx, endpoints[0],
			grpc.WithPerRPCCredentials(helpers.TenantGRPCCredentials(t)))
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })

		_, err = proto.NewQuicBaaSClient(conn).ClearCache(ctx, &proto.ClearCacheRequest{})
		require.Error(t, err, "a tenant Admin's flush must be refused")
		require.Equal(t, codes.PermissionDenied, status.Code(err), "refusal: %v", err)
		assertKept(t)
	})

	t.Run("MCP", func(t *testing.T) {
		endpoints := helpers.GetMCPEndpoints()
		require.NotEmpty(t, endpoints, "no MCP endpoint configured")
		tlsCfg, err := helpers.IntegrationTLSConfig()
		require.NoError(t, err)
		client, err := quicbaas.NewClient(endpoints[0],
			quicbaas.WithMCP(), quicbaas.WithTLSConfig(tlsCfg), quicbaas.WithTimeout(30*time.Second),
			quicbaas.WithAuthToken(tenantAdminBearer(t)))
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() })

		// The SDK refuses an empty request locally, so the request must name what to clear for the server to decide it.
		_, err = client.Cache().ClearCache(ctx, &quicbaas.ClearCacheRequest{All: true})
		require.Error(t, err, "a tenant Admin's flush must be refused")
		require.Truef(t, sdkerrors.IsForbidden(err), "refusal must be a permission denial, got %T: %v", err, err)
		assertKept(t)
	})
}

// putOperatorKV stores value under key as the tenant operator, through the
// REST KV API of the node at endpoint.
func putOperatorKV(t *testing.T, ctx context.Context, endpoint, key, value string) {
	t.Helper()
	body, err := json.Marshal(value)
	require.NoError(t, err)
	kvURL := endpoint + "/api/v1/kv/" + tenantAdminFlushEntityType + "/" + url.PathEscape(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, kvURL, bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := helpers.NewTenantOperatorHTTPClient(t, 30*time.Second).Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	require.Less(t, resp.StatusCode, 300, "PUT %s: %s", kvURL, respBody)
}

// tenantAdminBearer returns the bearer the tenant principal, a tenant Admin,
// sends on gRPC.
func tenantAdminBearer(t *testing.T) string {
	t.Helper()
	md, err := helpers.TenantGRPCCredentials(t).GetRequestMetadata(context.Background())
	require.NoError(t, err)
	token, ok := strings.CutPrefix(md["authorization"], "Bearer ")
	require.True(t, ok && token != "", "tenant credentials sent no bearer")
	return token
}
