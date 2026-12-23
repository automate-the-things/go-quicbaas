//go:build integration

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

package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/quic-go/quic-go/http3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// retiredDEKRequest is one request of the path-addressed DEK REST surface
// that row #1653 retired (R4, owner decision 2026-12-09).
type retiredDEKRequest struct {
	method string
	path   string
	body   string
}

// retiredDEKRequests covers every route the /api/v1/kms/deks table served,
// each verb's suffix included. Before the retirement the list answered 200
// and the create and set-default bodies 400, so the test fails on a server
// that still serves the routes.
var retiredDEKRequests = []retiredDEKRequest{
	{http.MethodGet, "/api/v1/kms/deks/", ""},
	{http.MethodPost, "/api/v1/kms/deks/", "{}"},
	{http.MethodGet, "/api/v1/kms/deks/retired/dek", ""},
	{http.MethodGet, "/api/v1/kms/deks/retired/dek/status", ""},
	{http.MethodGet, "/api/v1/kms/deks/retired/dek/reencrypt", ""},
	{http.MethodPost, "/api/v1/kms/deks/retired/dek/rotate", ""},
	{http.MethodPost, "/api/v1/kms/deks/retired/dek/set-default", ""},
	{http.MethodPost, "/api/v1/kms/deks/retired/dek/reencrypt", ""},
	{http.MethodPut, "/api/v1/kms/deks/retired/dek/safety", `{"max_operations":1000}`},
	{http.MethodPut, "/api/v1/kms/deks/default", "{}"},
	{http.MethodDelete, "/api/v1/kms/deks/retired/dek/safety", ""},
	{http.MethodDelete, "/api/v1/kms/deks/retired/dek", ""},
}

// retiredDEKMCPTools are the eleven path-addressed DEK tools the MCP server
// served before the retirement.
var retiredDEKMCPTools = []string{
	"quicbaas_dek_create",
	"quicbaas_dek_get",
	"quicbaas_dek_list",
	"quicbaas_dek_rotate",
	"quicbaas_dek_delete",
	"quicbaas_dek_status",
	"quicbaas_dek_set_default",
	"quicbaas_dek_set_safety",
	"quicbaas_dek_clear_safety",
	"quicbaas_dek_start_reencryption",
	"quicbaas_dek_get_reencryption_progress",
}

// TestDEKPathAddressedSurfaceRetired proves the path-addressed DEK surface
// is gone from the served paths (row #1653, R4): every /api/v1/kms/deks
// request of an authenticated system admin answers 404 on REST and QUIC, and
// a tools/call of each former quicbaas_dek_* tool is refused on MCP as a
// tool that is not found. The tenant keyring that replaces it stays served
// (TestDEKTenantKeyring). gRPC and Unix lost their DEK service before; the
// embedded transport's DEK handlers go with the SDK's DEK client.
func TestDEKPathAddressedSurfaceRetired(t *testing.T) {
	exclude := []Transport{TransportGRPC, TransportUnix, TransportEmbedded}
	RunForTransports(t, "DEKPathAddressedSurfaceRetired", exclude, func(t *testing.T, runner *TestRunner) {
		switch runner.transport {
		case TransportREST:
			requireDEKRoutesNotFound(t, helpers.NewHTTPClient(30*time.Second), runner.address)
		case TransportQUIC:
			tlsCfg, err := helpers.IntegrationTLSConfig()
			require.NoError(t, err, "integration TLS config")
			h3 := &http3.Transport{TLSClientConfig: helpers.QUICTLSConfig(tlsCfg)}
			defer func() { _ = h3.Close() }()
			requireDEKRoutesNotFound(t, &http.Client{Transport: h3, Timeout: 30 * time.Second}, "https://"+runner.address)
		case TransportMCP:
			for _, tool := range retiredDEKMCPTools {
				cmd := CommandDef{
					Name:    "mcp call " + tool,
					Args:    []string{"mcp", "call", tool, "--args", `{"path":"retired/dek"}`},
					Timeout: 30 * time.Second,
				}
				stdout, stderr, err := runner.Run(cmd)
				require.Error(t, err, "[mcp] %s succeeded but the tool is retired: stdout=%s", tool, stdout)
				out := strings.ToLower(stdout + stderr)
				assert.Contains(t, out, "invalid_input", "[mcp] %s must be refused as invalid_input: stdout=%s stderr=%s", tool, stdout, stderr)
				assert.Contains(t, out, "tool '"+tool+"' not found: tool not found", "[mcp] %s must be refused as a tool that is not found: stdout=%s stderr=%s", tool, stdout, stderr)
			}
		default:
			t.Fatalf("transport %s is not one this test covers", runner.transport)
		}
	})
}

// requireDEKRoutesNotFound sends each retired request to baseURL with the
// fixture system admin's bearer, the principal that every former route
// admitted, and requires the router's 404.
func requireDEKRoutesNotFound(t *testing.T, client *http.Client, baseURL string) {
	t.Helper()
	restEndpoints := helpers.GetRESTEndpoints()
	require.NotEmpty(t, restEndpoints, "no REST endpoint for the system admin login")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	bearer, _, err := helpers.AuthPIVSession(ctx, restEndpoints[0], "", "", "")
	require.NoError(t, err, "system admin login (PIV)")

	for _, rq := range retiredDEKRequests {
		name := rq.method + " " + rq.path
		var body io.Reader
		if rq.body != "" {
			body = strings.NewReader(rq.body)
		}
		req, err := http.NewRequestWithContext(ctx, rq.method, strings.TrimSuffix(baseURL, "/")+rq.path, body)
		require.NoError(t, err, "build %s", name)
		req.Header.Set("Authorization", "Bearer "+bearer)
		if rq.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}

		status, respBody, err := doRetiredDEKRequest(client, req)
		require.NoError(t, err, "send %s", name)
		assert.Equal(t, http.StatusNotFound, status, "%s must answer 404 now the route is retired: %s", name, respBody)
	}
}

// doRetiredDEKRequest sends req and returns its status and the first part of
// its body, closing the body on every path.
func doRetiredDEKRequest(client *http.Client, req *http.Request) (int, string, error) {
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("%s %s: %w", req.Method, req.URL.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 512))
	if err != nil {
		return resp.StatusCode, "", fmt.Errorf("read %s %s response: %w", req.Method, req.URL.Path, err)
	}
	return resp.StatusCode, string(b), nil
}
