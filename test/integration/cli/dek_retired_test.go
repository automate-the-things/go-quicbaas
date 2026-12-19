// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

//go:build integration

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

// retiredDEKRequests are requests to the path-addressed DEK routes retired
// under /api/v1/kms/deks (docs/plans/1653.md slice 7, R4), one per method
// and pattern the route table served: list, create, get, rotate, set
// default, set safety and delete.
var retiredDEKRequests = []struct {
	method string
	path   string
	body   string
}{
	{http.MethodGet, "/api/v1/kms/deks/", ""},
	{http.MethodPost, "/api/v1/kms/deks/", `{"path":"retired-probe"}`},
	{http.MethodGet, "/api/v1/kms/deks/retired-probe", ""},
	{http.MethodPost, "/api/v1/kms/deks/retired-probe/rotate", `{}`},
	{http.MethodPut, "/api/v1/kms/deks/default", `{"path":"retired-probe"}`},
	{http.MethodPut, "/api/v1/kms/deks/retired-probe/safety", `{"max_operations":1}`},
	{http.MethodDelete, "/api/v1/kms/deks/retired-probe", ""},
}

// retiredDEKToolNames are the quicbaas_dek_* MCP tools retired with the
// routes.
var retiredDEKToolNames = []string{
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

// TestDEKPathAddressedSurfaceRetired checks, on the served paths, that the
// path-addressed DEK surface is gone: as the system admin, every request to
// the /api/v1/kms/deks routes answers 404 on REST and on QUIC (HTTP/3 on the
// REST port), and `quicbaas mcp call` of every former quicbaas_dek_* tool
// fails as an unknown tool, which removing only the tool's authorization row
// cannot produce (an unmapped registered tool is refused as not permitted).
// gRPC and Unix lost their DEK service before this slice; the tenant keyring
// (TestDEKTenantKeyring) is the DEK surface that stays.
func TestDEKPathAddressedSurfaceRetired(t *testing.T) {
	RunForTransports(t, "DEKPathAddressedSurfaceRetired", []Transport{TransportGRPC, TransportUnix},
		func(t *testing.T, runner *TestRunner) {
			switch runner.transport {
			case TransportMCP:
				requireRetiredDEKToolsUnknown(t, runner)
			case TransportREST:
				requireRetiredDEKRoutesNotFound(t, runner.address, false)
			case TransportQUIC:
				requireRetiredDEKRoutesNotFound(t, "https://"+runner.address, true)
			default:
				t.Fatalf("no retired DEK check for transport %s", runner.transport)
			}
		})
}

// requireRetiredDEKRoutesNotFound sends every retiredDEKRequests entry to
// baseURL with the system admin's bearer, over HTTP/3 when overQUIC is set,
// and requires 404 for each. A still-served route on the same client must
// answer first, so a wrong address cannot pass the check by answering 404 to
// everything.
func requireRetiredDEKRoutesNotFound(t *testing.T, baseURL string, overQUIC bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	restEndpoints := helpers.GetRESTEndpoints()
	require.NotEmpty(t, restEndpoints, "no REST endpoint to authenticate the system admin")
	bearer, _, err := helpers.AuthPIVSession(ctx, restEndpoints[0], "", "", "")
	require.NoError(t, err, "system admin authentication")

	tlsCfg, err := helpers.IntegrationTLSConfig()
	require.NoError(t, err, "integration TLS config")

	client := &http.Client{Timeout: 30 * time.Second}
	if overQUIC {
		h3 := &http3.Transport{TLSClientConfig: helpers.QUICTLSConfig(tlsCfg)}
		defer func() {
			if cerr := h3.Close(); cerr != nil {
				t.Logf("close HTTP/3 transport: %v", cerr)
			}
		}()
		client.Transport = h3
	} else {
		h1 := &http.Transport{TLSClientConfig: tlsCfg}
		defer h1.CloseIdleConnections()
		client.Transport = h1
	}

	status, body, err := sendRetiredDEKProbe(ctx, client, bearer, http.MethodGet, baseURL+"/api/v1/health/ready", "")
	require.NoError(t, err, "the node's health route over %s", baseURL)
	require.Equal(t, http.StatusOK, status, "the node's health route must answer: %s", body)

	for _, req := range retiredDEKRequests {
		t.Run(req.method+" "+req.path, func(t *testing.T) {
			status, body, err := sendRetiredDEKProbe(ctx, client, bearer, req.method, baseURL+req.path, req.body)
			require.NoError(t, err, "%s %s", req.method, req.path)
			assert.Equal(t, http.StatusNotFound, status,
				"%s %s must not be served: %s", req.method, req.path, body)
		})
	}
}

// sendRetiredDEKProbe sends one request with bearer and returns its status
// and up to 512 bytes of its body.
func sendRetiredDEKProbe(ctx context.Context, client *http.Client, bearer, method, url, body string) (int, string, error) {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return 0, "", fmt.Errorf("build %s %s: %w", method, url, err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("send %s %s: %w", method, url, err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(io.LimitReader(resp.Body, 512))
	if err != nil {
		return resp.StatusCode, "", fmt.Errorf("read %s %s: %w", method, url, err)
	}
	return resp.StatusCode, string(got), nil
}

// requireRetiredDEKToolsUnknown calls every retired tool through `quicbaas
// mcp call` and requires the server's unknown-tool refusal naming it
// (mcp-go's "tool '<name>' not found", or the bespoke registry's "unknown
// tool: <name>"), not the not-permitted refusal of a registered tool.
func requireRetiredDEKToolsUnknown(t *testing.T, runner *TestRunner) {
	t.Helper()
	for _, tool := range retiredDEKToolNames {
		t.Run(tool, func(t *testing.T) {
			stdout, stderr, err := runner.Run(CommandDef{
				Name:    "mcp call " + tool + " (retired)",
				Args:    []string{"mcp", "call", tool, "--args", `{"path":"retired-probe"}`},
				Timeout: 30 * time.Second,
			})
			out := stdout + stderr
			require.Error(t, err, "retired tool %s still answers: %s", tool, out)
			assert.NotContains(t, out, mcpUnmappedToolRefusal,
				"%s is still registered (refused only for its missing permission row)", tool)
			assert.True(t,
				strings.Contains(out, "tool '"+tool+"' not found") ||
					strings.Contains(out, "unknown tool: "+tool),
				"%s must be refused as an unknown tool: %s", tool, out)
		})
	}
}
