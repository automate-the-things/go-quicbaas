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
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// newIAMListServer starts an MCP server whose user, role and tenant list tools
// serve total entries the way the server's do: they read limit (default 100)
// and offset, and answer the window with total_count set to its length. It
// returns a transport to the server and the count of the calls the tools get.
func newIAMListServer(t *testing.T, total int) (*Transport, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
	for tool, field := range map[string]string{
		"quicbaas_iam_user_list":   "users",
		"quicbaas_iam_role_list":   "roles",
		"quicbaas_iam_tenant_list": "tenants",
	} {
		srv.AddTool(mcpgo.NewTool(tool), func(_ context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
			calls.Add(1)
			args := req.GetArguments()
			for _, name := range []string{"page_size", "page_token"} {
				if v, ok := args[name]; ok {
					t.Errorf("%s received %s = %v, which it does not read", tool, name, v)
				}
			}
			limit := req.GetInt("limit", 100)
			offset := req.GetInt("offset", 0)
			entries := []map[string]interface{}{}
			for i := offset; i < total && i < offset+limit; i++ {
				id := fmt.Sprintf("e-%03d", i)
				entries = append(entries, map[string]interface{}{"id": id, "name": id})
			}
			return mcpgo.NewToolResultText(string(mustMarshalJSON(map[string]interface{}{
				field:         entries,
				"total_count": len(entries),
			}))), nil
		})
	}

	httpSrv := servertest.NewTestStreamableHTTPServer(srv)
	t.Cleanup(httpSrv.Close)
	tr, err := New(&transport.Config{Address: httpSrv.URL, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("failed to create transport: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return tr, calls
}

// iamListClients names the three lists and reads one page of each through its
// SDK client, returning the page's ids.
var iamListClients = []struct {
	name string
	list func(tr transport.Transport, pageSize int, token string) ([]string, iam.PaginationInfo, error)
}{
	{"users", func(tr transport.Transport, pageSize int, token string) ([]string, iam.PaginationInfo, error) {
		resp, err := iam.NewUserClient(tr).List(context.Background(), "t1", &iam.ListUsersRequest{PageSize: pageSize, PageToken: token})
		if err != nil {
			return nil, iam.PaginationInfo{}, err
		}
		ids := make([]string, 0, len(resp.Users))
		for _, u := range resp.Users {
			ids = append(ids, u.ID)
		}
		return ids, resp.Pagination, nil
	}},
	{"roles", func(tr transport.Transport, pageSize int, token string) ([]string, iam.PaginationInfo, error) {
		resp, err := iam.NewRoleClient(tr).List(context.Background(), "t1", &iam.ListRolesRequest{PageSize: pageSize, PageToken: token})
		if err != nil {
			return nil, iam.PaginationInfo{}, err
		}
		ids := make([]string, 0, len(resp.Roles))
		for _, r := range resp.Roles {
			ids = append(ids, r.ID)
		}
		return ids, resp.Pagination, nil
	}},
	{"tenants", func(tr transport.Transport, pageSize int, token string) ([]string, iam.PaginationInfo, error) {
		resp, err := iam.NewTenantClient(tr).List(context.Background(), &iam.ListTenantsRequest{PageSize: pageSize, PageToken: token})
		if err != nil {
			return nil, iam.PaginationInfo{}, err
		}
		ids := make([]string, 0, len(resp.Tenants))
		for _, tn := range resp.Tenants {
			ids = append(ids, tn.ID)
		}
		return ids, resp.Pagination, nil
	}},
}

// walkIAMList follows NextPageToken from the first page to the last and checks
// that wantPages pages hold each of the total entries once.
func walkIAMList(t *testing.T, list func(token string) ([]string, iam.PaginationInfo, error), pageSize, total, wantPages int) {
	t.Helper()
	const maxCalls = 10
	seen := map[string]bool{}
	token := ""
	pages := 0
	for {
		if pages == maxCalls {
			t.Fatalf("the list does not end after %d calls", maxCalls)
		}
		ids, pagination, err := list(token)
		if err != nil {
			t.Fatalf("List(token %q): %v", token, err)
		}
		pages++
		if len(ids) > pageSize {
			t.Fatalf("page %d holds %d entries, more than the requested %d", pages, len(ids), pageSize)
		}
		for _, id := range ids {
			if seen[id] {
				t.Fatalf("%s listed twice", id)
			}
			seen[id] = true
		}
		if pagination.PageSize != pageSize {
			t.Errorf("page %d: PageSize = %d, want %d", pages, pagination.PageSize, pageSize)
		}
		if want := pages < wantPages; pagination.HasMore != want {
			t.Errorf("page %d: HasMore = %v, want %v", pages, pagination.HasMore, want)
		}
		if pagination.NextPageToken == "" {
			break
		}
		token = pagination.NextPageToken
	}
	if pages != wantPages || len(seen) != total {
		t.Fatalf("walked %d pages and %d entries, want %d and %d", pages, len(seen), wantPages, total)
	}
	for i := 0; i < total; i++ {
		if id := fmt.Sprintf("e-%03d", i); !seen[id] {
			t.Fatalf("%s is missing from the walk", id)
		}
	}
}

// TestIAMList_MCP_WalksEveryPage pins #2335 over MCP: a user, role or tenant
// list longer than one page is walked to its end, every entry once.
func TestIAMList_MCP_WalksEveryPage(t *testing.T) {
	for _, tt := range iamListClients {
		t.Run(tt.name, func(t *testing.T) {
			tr, _ := newIAMListServer(t, 250)
			walkIAMList(t, func(token string) ([]string, iam.PaginationInfo, error) {
				return tt.list(tr, 100, token)
			}, 100, 250, 3)
		})
	}
}

// TestIAMList_MCP_RejectsBadToken covers a malformed token: the list is
// refused before any tool is called.
func TestIAMList_MCP_RejectsBadToken(t *testing.T) {
	for _, tt := range iamListClients {
		t.Run(tt.name, func(t *testing.T) {
			tr, calls := newIAMListServer(t, 5)
			if _, _, err := tt.list(tr, 2, "x"); !errors.IsInvalidInput(err) {
				t.Fatalf("error = %v, want an invalid input error", err)
			}
			if n := calls.Load(); n != 0 {
				t.Fatalf("the tools got %d calls, want none", n)
			}
		})
	}
}

// TestIAMList_MCP_NilRequestIsTheFirstPage covers a request with no body: it
// is the first page of the default size, and the reply names the next one.
func TestIAMList_MCP_NilRequestIsTheFirstPage(t *testing.T) {
	tr, _ := newIAMListServer(t, 101)
	resp, err := tr.Request(context.Background(), "quicbaas.IAM.Tenant", "List", nil)
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	reply, ok := resp.(map[string]interface{})
	if !ok {
		t.Fatalf("reply = %T, want a map", resp)
	}
	if rows, _ := reply["tenants"].([]interface{}); len(rows) != 100 {
		t.Fatalf("listed %d tenants, want 100", len(rows))
	}
	pagination, _ := reply["pagination"].(map[string]interface{})
	if pagination["next_page_token"] != "100" {
		t.Fatalf("pagination = %v, want the next page at 100", pagination)
	}
}

// TestIAMTenantList_MCP_KeepsTheProvisioningState covers an unfinished tenant
// in the tool's reply: its state reaches the client, and a finished tenant has
// none.
func TestIAMTenantList_MCP_KeepsTheProvisioningState(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "quicbaas_iam_tenant_list",
		rawText:  `{"tenants":[{"id":"t1","provisioning":{"state":"rolling-back"}},{"id":"t2"}],"total_count":2}`,
	})
	t.Cleanup(cleanup)

	resp, err := iam.NewTenantClient(tr).List(context.Background(), &iam.ListTenantsRequest{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(resp.Tenants) != 2 {
		t.Fatalf("listed %d tenants, want 2", len(resp.Tenants))
	}
	if got := resp.Tenants[0].Provisioning; got == nil || got.State != iam.TenantProvisioningRollingBack {
		t.Errorf("provisioning of t1 = %+v, want state %q", got, iam.TenantProvisioningRollingBack)
	}
	if got := resp.Tenants[1].Provisioning; got != nil {
		t.Errorf("provisioning of t2 = %+v, want nil", got)
	}
}
