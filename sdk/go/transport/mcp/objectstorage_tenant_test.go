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
	"sync"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"

	osclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// tenantObjectTools keeps the key ns:a in tenants a and b. The caller's
// credential is tenant a's: a call that names no tenant acts on a, and one
// that names another is refused, as the server does.
type tenantObjectTools struct {
	mu      sync.Mutex
	objects map[string]bool
	named   []string
}

func (s *tenantObjectTools) delete(_ context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tenant := req.GetString("tenant_id", "")
	s.named = append(s.named, tenant)
	if tenant == "" {
		tenant = "a"
	}
	if tenant != "a" {
		res := mcpgo.NewToolResultError("another tenant")
		res.StructuredContent = ToolError{Code: MCPPermissionDenied}
		return res, nil
	}
	delete(s.objects, tenant)
	return mcpgo.NewToolResultText(`{"key":"ns:a","success":true,"permanent":true}`), nil
}

func newTenantObjectClient(t *testing.T) (osclient.Client, *tenantObjectTools) {
	t.Helper()
	store := &tenantObjectTools{objects: map[string]bool{"a": true, "b": true}}
	srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
	srv.AddTool(mcpgo.NewTool("quicbaas_object_delete"), store.delete)
	srv.AddTool(mcpgo.NewTool("quicbaas_object_batch_delete"), store.delete)
	httpSrv := servertest.NewTestStreamableHTTPServer(srv)
	t.Cleanup(httpSrv.Close)
	tr, err := New(&transport.Config{Address: httpSrv.URL, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return osclient.NewClient(tr), store
}

// The tenant bound to the context is the target of an object call whose
// request names none: tenant a's credential under a context for b is refused
// and a's object of the same key stays.
func TestObjectStorageMCP_ContextTenant(t *testing.T) {
	bound := transport.ContextWithTenant(context.Background(), "b")
	verbs := map[string]func(osclient.Client, context.Context, string) error{
		"DeleteObject": func(c osclient.Client, ctx context.Context, tenant string) error {
			_, err := c.DeleteObject(ctx, &osclient.DeleteObjectRequest{Key: "ns:a", TenantID: tenant, Permanent: true})
			return err
		},
		"BatchDeleteObjects": func(c osclient.Client, ctx context.Context, tenant string) error {
			_, err := c.BatchDeleteObjects(ctx, &osclient.BatchDeleteObjectsRequest{Keys: []string{"ns:a"}, TenantID: tenant, Permanent: true})
			return err
		},
	}
	for name, del := range verbs {
		t.Run(name, func(t *testing.T) {
			client, store := newTenantObjectClient(t)
			if err := del(client, bound, ""); !sdkerrors.IsForbidden(err) {
				t.Errorf("context tenant b: got %v, want the server's refusal", err)
			}
			if len(store.named) != 1 || store.named[0] != "b" {
				t.Errorf("the call named tenants %v, want the bound b", store.named)
			}
			if err := del(client, bound, "a"); !sdkerrors.IsInvalidInput(err) {
				t.Errorf("conflicting tenants: got %v, want an invalid-input refusal", err)
			}
			if len(store.named) != 1 {
				t.Errorf("the conflicting call reached the server: %v", store.named)
			}
			if !store.objects["a"] || !store.objects["b"] {
				t.Errorf("a refused delete removed an object: %v", store.objects)
			}
			if err := del(client, context.Background(), ""); err != nil {
				t.Errorf("delete in the caller's own tenant: %v", err)
			}
			if store.objects["a"] || !store.objects["b"] {
				t.Errorf("want only a's object removed: %v", store.objects)
			}
		})
	}
}
