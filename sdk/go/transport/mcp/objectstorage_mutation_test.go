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

package mcp

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"

	osclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// newUnavailableObjectToolServer serves tool, which always fails with the
// retryable MCPServiceUnavailable code, and counts its calls.
func newUnavailableObjectToolServer(t *testing.T, tool string) (*transport.Config, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
	srv.AddTool(mcpgo.NewTool(tool), func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		calls.Add(1)
		res := mcpgo.NewToolResultError("reply lost")
		res.StructuredContent = ToolError{Code: MCPServiceUnavailable}
		return res, nil
	})
	httpSrv := servertest.NewTestStreamableHTTPServer(srv)
	t.Cleanup(httpSrv.Close)
	return &transport.Config{
		Address:         httpSrv.URL,
		Timeout:         5 * time.Second,
		MaxRetries:      3,
		RetryBackoff:    time.Millisecond,
		MaxRetryBackoff: time.Millisecond,
	}, &calls
}

// An object put or delete is sent once even when the error is retryable: a
// replay after a lost reply could undo a later write to the same key.
func TestRequest_ObjectMutationsAreSentOnce(t *testing.T) {
	cases := []struct {
		tool   string
		method string
		req    interface{}
	}{
		{"quicbaas_object_delete", "DeleteObject", &osclient.DeleteObjectRequest{Key: "ns:a", TenantID: "t1", Permanent: true}},
		{"quicbaas_object_put", "PutObject", &osclient.PutObjectRequest{Key: "ns:a", TenantID: "t1", Value: []byte("v")}},
	}
	for _, tc := range cases {
		t.Run(tc.method, func(t *testing.T) {
			cfg, calls := newUnavailableObjectToolServer(t, tc.tool)
			tr, err := New(cfg)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			defer tr.Close()

			if _, err := tr.Request(context.Background(), "quicbaas.ObjectStorage", tc.method, tc.req); err == nil {
				t.Fatal("expected the unavailable error")
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("%s called %d times, want exactly 1", tc.tool, got)
			}
		})
	}
}

// Object reads keep the configured retry policy.
func TestRequest_ObjectReadsRetry(t *testing.T) {
	cfg, calls := newUnavailableObjectToolServer(t, "quicbaas_object_get")
	tr, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer tr.Close()

	if _, err := tr.Request(context.Background(), "quicbaas.ObjectStorage", "GetObject", &osclient.GetObjectRequest{Key: "ns:a", TenantID: "t1"}); err == nil {
		t.Fatal("expected the unavailable error")
	}
	if got := calls.Load(); got != 4 {
		t.Errorf("quicbaas_object_get called %d times, want 4 (1 + 3 retries)", got)
	}
}
