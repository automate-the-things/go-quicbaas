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

// http_status_test.go pins that an MCP call refused with HTTP 403 reads as
// sdkerrors.IsForbidden on every call path, that a 401 or 403 during session
// setup keeps its code, and that every other status keeps its own.

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	mcpclienttransport "github.com/mark3labs/mcp-go/client/transport"
	mcpserver "github.com/mark3labs/mcp-go/server"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// refusal is how a refusingMCPServer answers one JSON-RPC method.
type refusal struct {
	method      string
	status      int
	contentType string // text/plain when empty
	body        string // the status text when empty
}

// newRefusingMCPServer starts a real MCP server behind a gateway that answers
// every message of r.method with r's status and body. It returns a transport
// wired to it and the number of messages refused so far.
func newRefusingMCPServer(t *testing.T, r refusal) (*Transport, *atomic.Int32) {
	t.Helper()
	inner := mcpserver.NewStreamableHTTPServer(mcpserver.NewMCPServer("TestServer", "1.0.0"))
	var refused atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		var msg struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &msg)
		if msg.Method != r.method {
			req.Body = io.NopCloser(bytes.NewReader(body))
			inner.ServeHTTP(w, req)
			return
		}
		refused.Add(1)
		contentType, text := r.contentType, r.body
		if contentType == "" {
			contentType = "text/plain; charset=utf-8"
		}
		if text == "" {
			text = http.StatusText(r.status)
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(r.status)
		_, _ = io.WriteString(w, text)
	}))
	t.Cleanup(srv.Close)
	tr, err := New(&sdktransport.Config{Address: srv.URL, Timeout: 5 * time.Second, RetryBackoff: time.Millisecond})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return tr, &refused
}

func requestKVGet(ctx context.Context, tr *Transport) error {
	_, err := tr.Request(ctx, "quicbaas.KV", "Get", map[string]interface{}{"id": 1})
	return err
}

// assertRefusedOnce checks err's code and that the server saw one call.
func assertRefusedOnce(t *testing.T, err error, want sdkerrors.ErrorCode, refused *atomic.Int32) {
	t.Helper()
	if err == nil {
		t.Fatal("err = nil, want an error")
	}
	if got := sdkerrors.Code(err); got != want {
		t.Errorf("code = %v, want %v (err %v)", got, want, err)
	}
	if got := refused.Load(); got != 1 {
		t.Errorf("server saw %d refused calls, want 1", got)
	}
}

func TestHTTP403IsForbidden(t *testing.T) {
	tests := []struct {
		name   string
		method string
		call   func(ctx context.Context, tr *Transport) error
	}{
		{"Request", "tools/call", requestKVGet},
		{"callToolText", "tools/call", func(ctx context.Context, tr *Transport) error {
			if err := tr.ensureInitialized(ctx); err != nil {
				return err
			}
			_, err := tr.callToolText(ctx, "qrdb_ts_query", nil)
			return err
		}},
		{"CallRPC", "tools/list", func(ctx context.Context, tr *Transport) error {
			_, err := tr.CallRPC(ctx, "tools/list", nil)
			return err
		}},
		{"NotifyRPC", "notifications/cancelled", func(ctx context.Context, tr *Transport) error {
			return tr.NotifyRPC(ctx, "notifications/cancelled", nil)
		}},
		{"initialize", "initialize", requestKVGet},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, refused := newRefusingMCPServer(t, refusal{method: tt.method, status: http.StatusForbidden})
			err := tt.call(context.Background(), tr)
			assertRefusedOnce(t, err, sdkerrors.CodeForbidden, refused)
			if !sdkerrors.IsForbidden(err) {
				t.Errorf("IsForbidden(err) = false for %v", err)
			}
		})
	}
}

func TestInitializeRefusalKeepsItsCode(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		want     sdkerrors.ErrorCode
		sentinel error
	}{
		{"401", http.StatusUnauthorized, sdkerrors.CodeUnauthorized, mcpclienttransport.ErrAuthorizationRequired},
		{"403", http.StatusForbidden, sdkerrors.CodeForbidden, mcpclienttransport.ErrLegacySSEServer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, refused := newRefusingMCPServer(t, refusal{method: "initialize", status: tt.status})
			err := requestKVGet(context.Background(), tr)
			assertRefusedOnce(t, err, tt.want, refused)
			var initErr *InitializationError
			if !stderrors.As(err, &initErr) {
				t.Errorf("errors.As(*InitializationError) = false for %v", err)
			}
			if !stderrors.Is(err, tt.sentinel) {
				t.Errorf("errors.Is(err, %v) = false for %v", tt.sentinel, err)
			}
		})
	}
}

func TestInitialize404StaysLegacyServer(t *testing.T) {
	tr, refused := newRefusingMCPServer(t, refusal{method: "initialize", status: http.StatusNotFound})
	err := requestKVGet(context.Background(), tr)
	assertRefusedOnce(t, err, sdkerrors.CodeUnknown, refused)
	if !stderrors.Is(err, mcpclienttransport.ErrLegacySSEServer) {
		t.Errorf("errors.Is(err, ErrLegacySSEServer) = false for %v", err)
	}
	if sdkerrors.IsForbidden(err) {
		t.Errorf("IsForbidden(err) = true for %v", err)
	}
}

func TestOtherStatusesOnToolCallKeepConnection(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			tr, refused := newRefusingMCPServer(t, refusal{method: "tools/call", status: status})
			err := requestKVGet(context.Background(), tr)
			assertRefusedOnce(t, err, sdkerrors.CodeConnection, refused)
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// A hop that gets no response must not leave an earlier hop's status behind.
func TestStatusRoundTripper_HopErrorClearsStatus(t *testing.T) {
	hopErr := stderrors.New("connection reset")
	var fail bool
	rt := &statusRoundTripper{base: roundTripFunc(func(*http.Request) (*http.Response, error) {
		if fail {
			return nil, hopErr
		}
		return &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}, nil
	})}
	ctx, rec := withStatusRecorder(context.Background())
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/mcp", http.NoBody).WithContext(ctx)

	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	_ = resp.Body.Close()
	if got := rec.status(); got != http.StatusForbidden {
		t.Errorf("status = %d, want 403", got)
	}

	fail = true
	resp, err = rt.RoundTrip(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !stderrors.Is(err, hopErr) {
		t.Fatalf("err = %v, want the hop's error", err)
	}
	if got := rec.status(); got != 0 {
		t.Errorf("status after a failed hop = %d, want 0", got)
	}
}

// A 403 whose body is a JSON-RPC error is answered by the MCP server itself:
// the JSON-RPC code is more precise than the status and wins.
func TestHTTP403WithJSONRPCErrorKeepsItsCode(t *testing.T) {
	t.Run("Request", func(t *testing.T) {
		tr, refused := newRefusingMCPServer(t, refusal{
			method: "tools/call", status: http.StatusForbidden, contentType: "application/json",
			body: `{"jsonrpc":"2.0","id":2,"error":{"code":-32602,"message":"bad params"}}`,
		})
		assertRefusedOnce(t, requestKVGet(context.Background(), tr), sdkerrors.CodeInvalidInput, refused)
	})
	t.Run("CallRPC", func(t *testing.T) {
		tr, refused := newRefusingMCPServer(t, refusal{
			method: "tools/list", status: http.StatusForbidden, contentType: "application/json",
			body: `{"jsonrpc":"2.0","id":1,"error":{"code":-32004,"message":"no such thing"}}`,
		})
		_, err := tr.CallRPC(context.Background(), "tools/list", nil)
		assertRefusedOnce(t, err, sdkerrors.CodeNotFound, refused)
	})
}
