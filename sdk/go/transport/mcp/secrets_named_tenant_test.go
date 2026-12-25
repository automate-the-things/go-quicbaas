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

package mcp_test

import (
	"context"
	"sync"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// TestTransport_SecretsNamedTenant drives each secrets verb from the SDK MCP
// transport through a real MCP server and checks the tool receives the
// tenant bound on the context as tenant_id, and no tenant_id when none is
// bound. A secrets call that dropped the bound tenant would run in the
// caller's own tenant without the server ever seeing the named target.
func TestTransport_SecretsNamedTenant(t *testing.T) {
	var mu sync.Mutex
	got := make(map[string]interface{})

	srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
	verbs := []string{"Store", "Get", "List", "Delete", "ListVersions", "Rotate", "Rollback", "UpdateStatus"}
	for _, verb := range verbs {
		srv.AddTool(mcpgo.NewTool(mcp.ToolName("quicbaas.Secrets", verb)),
			func(_ context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
				mu.Lock()
				defer mu.Unlock()
				tenant, present := req.GetArguments()["tenant_id"]
				if !present {
					tenant = nil
				}
				got[req.Params.Name] = tenant
				return mcpgo.NewToolResultText("{}"), nil
			})
	}
	httpSrv := servertest.NewTestStreamableHTTPServer(srv)
	defer httpSrv.Close()

	tr, err := mcp.New(&transport.Config{Address: httpSrv.URL, Timeout: 5 * time.Second},
		mcp.WithInsecurePlaintextCredentials())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer tr.Close()

	for _, tenant := range []string{"tenant-a", ""} {
		ctx := context.Background()
		if tenant != "" {
			ctx = transport.ContextWithTenant(ctx, tenant)
		}
		for _, verb := range verbs {
			body := map[string]interface{}{"path": "app/db"}
			if _, err := tr.Request(ctx, "quicbaas.Secrets", verb, body); err != nil {
				t.Fatalf("%s (tenant %q): %v", verb, tenant, err)
			}
			mu.Lock()
			arg, reached := got[mcp.ToolName("quicbaas.Secrets", verb)]
			mu.Unlock()
			if !reached {
				t.Fatalf("%s (tenant %q) never reached the tool", verb, tenant)
			}
			if tenant == "" {
				if arg != nil {
					t.Errorf("%s with no bound tenant sent tenant_id %v", verb, arg)
				}
				continue
			}
			if arg != tenant {
				t.Errorf("%s sent tenant_id %v, want %q", verb, arg, tenant)
			}
		}
	}
}
