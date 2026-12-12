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

package quicbaas

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
)

// plaintextBarrierStatus asks for the barrier status through c.
func plaintextBarrierStatus(t *testing.T, c Client) error {
	t.Helper()
	barrier, err := c.Security().Barrier()
	if err != nil {
		t.Fatalf("Security().Barrier(): %v", err)
	}
	_, err = barrier.BarrierStatus(context.Background())
	return err
}

func plaintextRESTServer(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sealed":false,"strategy":"passphrase"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func plaintextMCPServer(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	server := mcpserver.NewMCPServer("plaintext-3200", "1.0.0")
	server.AddTool(mcpgo.NewTool("qrdb_barrier_status"), func(_ context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		return mcpgo.NewToolResultText(`{"sealed":true,"strategy":"shamir"}`), nil
	})
	handler := mcpserver.NewStreamableHTTPServer(server)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPlaintextCredential_RESTRefusedByDefault(t *testing.T) {
	var hits atomic.Int32
	srv := plaintextRESTServer(t, &hits)
	c, err := NewClient(srv.URL, WithREST(), WithAuthToken("t-3200"))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	err = plaintextBarrierStatus(t, c)
	if !stderrors.Is(err, rest.ErrPlaintextBearer) {
		t.Fatalf("err = %v, want rest.ErrPlaintextBearer", err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("plaintext server received %d requests, want 0", n)
	}
}

func TestPlaintextCredential_RESTAllowedWithOption(t *testing.T) {
	var hits atomic.Int32
	srv := plaintextRESTServer(t, &hits)
	c, err := NewClient(srv.URL, WithREST(), WithAuthToken("t-3200"), WithInsecurePlaintextCredentials())
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := plaintextBarrierStatus(t, c); err != nil {
		t.Fatalf("BarrierStatus with the option: %v", err)
	}
	if hits.Load() == 0 {
		t.Fatal("barrier status never reached the server")
	}
}

func TestPlaintextCredential_MCPRefusedByDefault(t *testing.T) {
	var hits atomic.Int32
	srv := plaintextMCPServer(t, &hits)
	c, err := NewClient(srv.URL, WithMCP(), WithAuthToken("t-3200"))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	err = plaintextBarrierStatus(t, c)
	if err == nil || !strings.Contains(err.Error(), "plaintext") {
		t.Fatalf("err = %v, want a plaintext-credentials refusal", err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("plaintext server received %d requests, want 0", n)
	}
}

func TestPlaintextCredential_MCPAllowedWithOption(t *testing.T) {
	var hits atomic.Int32
	srv := plaintextMCPServer(t, &hits)
	c, err := NewClient(srv.URL, WithMCP(), WithAuthToken("t-3200"), WithInsecurePlaintextCredentials())
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := plaintextBarrierStatus(t, c); err != nil {
		t.Fatalf("BarrierStatus with the option: %v", err)
	}
	if hits.Load() == 0 {
		t.Fatal("barrier status never reached the server")
	}
}
