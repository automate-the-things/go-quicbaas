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
	"strings"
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

// batchPutCall is what one batch put told the server.
type batchPutCall struct{ tenant, backend string }

// newBatchPutTransport returns an MCP transport to a server that records each
// batch put it receives.
func newBatchPutTransport(t *testing.T) (*Transport, func() []batchPutCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []batchPutCall
	srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
	srv.AddTool(mcpgo.NewTool("quicbaas_object_batch_put"), func(_ context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, batchPutCall{req.GetString("tenant_id", ""), req.GetString("target_backend", "")})
		return mcpgo.NewToolResultText(`{"results":[{"key":"ns:a","success":true},{"key":"ns:b","success":true}]}`), nil
	})
	httpSrv := servertest.NewTestStreamableHTTPServer(srv)
	t.Cleanup(httpSrv.Close)
	tr, err := New(&transport.Config{Address: httpSrv.URL, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return tr, func() []batchPutCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]batchPutCall(nil), calls...)
	}
}

func batchOf(a, b batchPutCall) *osclient.BatchPutObjectsRequest {
	return &osclient.BatchPutObjectsRequest{Objects: []*osclient.PutObjectRequest{
		{Key: "ns:a", Value: []byte("a"), TenantID: a.tenant, TargetBackend: a.backend},
		{Key: "ns:b", Value: []byte("b"), TenantID: b.tenant, TargetBackend: b.backend},
	}}
}

// The tool takes one tenant and one target backend for a whole batch: a batch
// whose objects differ in either is refused and sends nothing, whichever
// object comes first and also when one of them names none.
func TestObjectStorageMCP_MixedBatchPutSendsNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		a, b batchPutCall
		what string
	}{
		"two tenants":                {batchPutCall{"a", ""}, batchPutCall{"b", ""}, "tenant"},
		"a tenant, then none":        {batchPutCall{"a", ""}, batchPutCall{"", ""}, "tenant"},
		"no tenant, then one":        {batchPutCall{"", ""}, batchPutCall{"b", ""}, "tenant"},
		"two backends":               {batchPutCall{"a", "hot"}, batchPutCall{"a", "cold"}, "target backend"},
		"a backend, then none":       {batchPutCall{"a", "hot"}, batchPutCall{"a", ""}, "target backend"},
		"no backend, then a backend": {batchPutCall{"a", ""}, batchPutCall{"a", "cold"}, "target backend"},
	} {
		t.Run(name, func(t *testing.T) {
			tr, calls := newBatchPutTransport(t)
			_, err := tr.Request(context.Background(), "quicbaas.ObjectStorage", "BatchPutObjects", batchOf(tc.a, tc.b))
			if !sdkerrors.IsInvalidInput(err) {
				t.Errorf("got %v, want an invalid-input refusal", err)
			} else if !strings.Contains(err.Error(), "more than one "+tc.what) {
				t.Errorf("the refusal %q does not name the %s", err, tc.what)
			}
			if sent := calls(); len(sent) != 0 {
				t.Errorf("the refused batch was sent as %+v", sent)
			}
		})
	}
}

// A batch whose objects agree is sent once with what they name, or with
// nothing named when none of them names anything.
func TestObjectStorageMCP_UniformBatchPutIsSent(t *testing.T) {
	for name, want := range map[string]batchPutCall{
		"tenant and backend": {"a", "cold"},
		"neither":            {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			tr, calls := newBatchPutTransport(t)
			if _, err := tr.Request(context.Background(), "quicbaas.ObjectStorage", "BatchPutObjects", batchOf(want, want)); err != nil {
				t.Fatalf("batch put: %v", err)
			}
			if sent := calls(); len(sent) != 1 || sent[0] != want {
				t.Errorf("sent %+v, want one call %+v", sent, want)
			}
		})
	}
}
