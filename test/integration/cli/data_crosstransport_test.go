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

//go:build integration

package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// =============================================================================
// Cross-transport data tests
// =============================================================================

// crossTransportDataCommand runs a data verb on whichever transport the runner
// drives, MCP included: over MCP the CLI's typed KV calls reach the
// quicbaas_kv_put/get/delete tools. Output is JSON so the test reads the
// exact bytes and the found flag.
func crossTransportDataCommand(verb string, args ...string) CommandDef {
	full := append([]string{"data", verb}, args...)
	full = append(full, "--output", "json")
	return CommandDef{
		Name:           "data " + verb,
		Args:           full,
		ExpectSuccess:  true,
		Timeout:        30 * time.Second,
		RequiresUnseal: true,
	}
}

// crossTransportRunners returns one authenticated MCP runner and one
// authenticated REST runner, failing the test when either transport is not enabled.
func crossTransportRunners(t *testing.T) (mcpRunner, restRunner *TestRunner) {
	t.Helper()
	for _, cfg := range GetTransportConfigs() {
		if !cfg.Enabled {
			continue
		}
		switch cfg.Transport {
		case TransportMCP:
			mcpRunner = NewTestRunner(t, cfg.Transport, cfg.Address)
			if err := mcpRunner.Authenticate(); err != nil {
				t.Fatalf("MCP authentication failed: %v", err)
			}
		case TransportREST:
			restRunner = NewTestRunner(t, cfg.Transport, cfg.Address)
			// Every transport presents its own session (RunForTransports):
			// REST no longer rides on a token file MCP's login left behind.
			if err := restRunner.Authenticate(); err != nil {
				t.Fatalf("REST authentication failed: %v", err)
			}
		}
	}
	if mcpRunner == nil || restRunner == nil {
		t.Fatalf("cross-transport test needs MCP and REST enabled (mcp=%v rest=%v)", mcpRunner != nil, restRunner != nil)
	}
	return mcpRunner, restRunner
}

// requireDataMiss runs `data get` and requires a miss: an answer with found
// false, or the NOT_FOUND error the CLI prints and exits non-zero on when the
// transport reports the miss as an error. MCP's quicbaas_kv_get does
// (pkg/api/mcp TestKVTools_GetNotFoundIsTheServiceNotFound), and its SDK
// transport maps the code to NOT_FOUND. Any other failure fails the test.
func requireDataMiss(t *testing.T, runner *TestRunner, entityType, id string) {
	t.Helper()
	get := crossTransportDataCommand("get", entityType, id)
	get.ExpectSuccess = false
	stdout, stderr, err := runner.Run(get)
	if err != nil {
		out := stdout + stderr
		if !strings.Contains(out, "NOT_FOUND") {
			t.Fatalf("data get %s/%s after delete failed with %v (stdout=%s stderr=%s), want a NOT_FOUND miss", entityType, id, err, stdout, stderr)
		}
		return
	}
	var got cli.GetResponse
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("data get %s/%s answered %q, not JSON: %v", entityType, id, stdout, err)
	}
	if got.Found {
		t.Fatalf("data get %s/%s after delete = found value %q, want a miss", entityType, id, got.Value)
	}
}

// TestDataCrossTransport_MCPWriteRESTReadDelete writes an entity over MCP,
// reads and deletes it over REST, then reads it over MCP again. REST is driven
// on the numeric entity route (GET and DELETE /api/v1/entities/{type}/{id}),
// because the CLI's REST KV path addresses a string key while MCP's KV tools
// address the numeric ID. Both reach the same KV service, so they agree on
// the stored JSON and the delete is seen. The SystemTenant subcase runs as the
// system admin; the Tenant subcase as the data-plane principal.
func TestDataCrossTransport_MCPWriteRESTReadDelete(t *testing.T) {
	cases := []struct {
		name   string
		tenant bool
	}{
		{name: "SystemTenant"},
		{name: "Tenant", tenant: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mcpRunner, _ := crossTransportRunners(t)
			client := helpers.NewHTTPClient(30 * time.Second)
			bearer := ""
			if tc.tenant {
				// Suites that read or write entities act as the data-plane
				// principal (docs/testing/multiprotocol-test-guide.md).
				mcpRunner.ActAsDataPlane()
				t.Cleanup(func() {
					if err := helpers.ReleaseDataPlaneTenants(); err != nil {
						t.Errorf("release data-plane tenants: %v", err)
					}
				})
				client = helpers.NewDataPlaneHTTPClient(t, 30*time.Second)
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				var err error
				bearer, err = helpers.AuthSystemAdminContext(ctx, helpers.GetRESTEndpoints()[0])
				if err != nil {
					t.Fatalf("system admin login: %v", err)
				}
			}
			rest := entityRoute{client: client, bearer: bearer}

			entityType := "xtransport_entity"
			id := strconv.FormatUint(uint64(time.Now().UnixNano()), 10)
			value := `{"probe":"cross-transport-value"}`
			mcpRunner.RunAndAssert(crossTransportDataCommand("put", entityType, id, value))

			got, found := rest.get(t, entityType, id)
			if !found || !jsonEqual(t, got, []byte(value)) {
				t.Fatalf("REST entity get after MCP put = found %v data %s, want found %s", found, got, value)
			}

			rest.delete(t, entityType, id)

			requireDataMiss(t, mcpRunner, entityType, id)
		})
	}
}

// entityRoute drives the numeric entity route GET and DELETE
// /api/v1/entities/{type}/{id}, which addresses the same numeric ID MCP's
// quicbaas_kv tools use, with a client and an optional bearer.
type entityRoute struct {
	client *http.Client
	bearer string
}

// do sends one request on the entity route and returns the status and body.
func (e entityRoute) do(t *testing.T, method, entityType, id string) (int, []byte) {
	t.Helper()
	url := helpers.GetRESTEndpoints()[0] + "/api/v1/entities/" + entityType + "/" + id
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	if e.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+e.bearer)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: read body: %v", method, url, err)
	}
	return resp.StatusCode, body
}

// get returns the entity's stored data and true, or nil and false on 404.
func (e entityRoute) get(t *testing.T, entityType, id string) (json.RawMessage, bool) {
	t.Helper()
	status, body := e.do(t, http.MethodGet, entityType, id)
	if status == http.StatusNotFound {
		return nil, false
	}
	if status != http.StatusOK {
		t.Fatalf("GET entity %s/%s = %d %s, want 200 or 404", entityType, id, status, body)
	}
	var resp struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("GET entity %s/%s answered %s, not JSON: %v", entityType, id, body, err)
	}
	return resp.Data, true
}

// delete removes the entity and requires a 2xx answer.
func (e entityRoute) delete(t *testing.T, entityType, id string) {
	t.Helper()
	status, body := e.do(t, http.MethodDelete, entityType, id)
	if status < 200 || status > 299 {
		t.Fatalf("DELETE entity %s/%s = %d %s, want 2xx", entityType, id, status, body)
	}
}

// jsonEqual reports whether two JSON documents decode to the same value.
func jsonEqual(t *testing.T, a, b []byte) bool {
	t.Helper()
	var va, vb any
	if err := json.Unmarshal(a, &va); err != nil {
		t.Fatalf("decode %s: %v", a, err)
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	return reflect.DeepEqual(va, vb)
}
