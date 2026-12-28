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

// authenticate_error_test.go pins that a failed login over MCP keeps its
// cause: only a login the server refused as such reads as unauthorized.

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

func TestAuthenticate_FailedLoginKeepsItsCause(t *testing.T) {
	const password = "correct-horse-battery"

	answer := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, http.StatusText(status), status)
		}
	}

	tests := []struct {
		name string
		// onLogin answers the login call in place of the MCP server. It gets
		// the caller's cancel function and a channel closed at test end.
		onLogin func(cancel context.CancelFunc, done <-chan struct{}) http.HandlerFunc
		// loginTool, when set, is the login tool the MCP server serves.
		loginTool mcpserver.ToolHandlerFunc
		timeout   time.Duration
		want      sdkerrors.ErrorCode
	}{
		{
			name: "HTTP 403",
			onLogin: func(context.CancelFunc, <-chan struct{}) http.HandlerFunc {
				return answer(http.StatusForbidden)
			},
			want: sdkerrors.CodeForbidden,
		},
		{
			name: "caller's deadline passes",
			onLogin: func(_ context.CancelFunc, done <-chan struct{}) http.HandlerFunc {
				return func(http.ResponseWriter, *http.Request) { <-done }
			},
			timeout: 500 * time.Millisecond,
			want:    sdkerrors.CodeTimeout,
		},
		{
			name: "caller cancels",
			onLogin: func(cancel context.CancelFunc, done <-chan struct{}) http.HandlerFunc {
				return func(http.ResponseWriter, *http.Request) {
					cancel()
					<-done
				}
			},
			want: sdkerrors.CodeCanceled,
		},
		{
			name: "HTTP 502",
			onLogin: func(context.CancelFunc, <-chan struct{}) http.HandlerFunc {
				return answer(http.StatusBadGateway)
			},
			want: sdkerrors.CodeConnection,
		},
		{
			name: "tool error unauthorized",
			loginTool: func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
				result := mcpgo.NewToolResultError("invalid credentials")
				result.StructuredContent = ToolError{Code: MCPAuthenticationRequired}
				return result, nil
			},
			want: sdkerrors.CodeUnauthorized,
		},
		{
			name: "unknown login tool",
			want: sdkerrors.CodeUnauthorized,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.timeout > 0 {
				var cancelTimeout context.CancelFunc
				ctx, cancelTimeout = context.WithTimeout(ctx, tt.timeout)
				defer cancelTimeout()
			}

			srv := mcpserver.NewMCPServer("TestServer", "1.0.0", mcpserver.WithToolCapabilities(false))
			if tt.loginTool != nil {
				srv.AddTool(mcpgo.NewTool("quicbaas_login"), tt.loginTool)
			}
			inner := mcpserver.NewStreamableHTTPServer(srv)
			done := make(chan struct{})
			httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read request body: %v", err)
				}
				var msg struct {
					Method string `json:"method"`
					Params struct {
						Name string `json:"name"`
					} `json:"params"`
				}
				_ = json.Unmarshal(body, &msg)
				if tt.onLogin != nil && msg.Method == "tools/call" && msg.Params.Name == "quicbaas_login" {
					tt.onLogin(cancel, done)(w, r)
					return
				}
				r.Body = io.NopCloser(bytes.NewReader(body))
				inner.ServeHTTP(w, r)
			}))
			// Close waits for the handlers, so release them first.
			defer httpSrv.Close()
			defer close(done)

			tr, err := New(&sdktransport.Config{Address: httpSrv.URL, Timeout: 10 * time.Second, RetryBackoff: time.Millisecond},
				WithCredentials("alice", password),
				WithInsecurePlaintextCredentials(),
			)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			defer func() { _ = tr.Close() }()

			_, err = tr.Request(ctx, "quicbaas.KV", "Get", map[string]interface{}{"id": 1})
			if err == nil {
				t.Fatal("err = nil, want a login failure")
			}
			if got := sdkerrors.Code(err); got != tt.want {
				t.Errorf("code = %v, want %v (err %v)", got, tt.want, err)
			}
			if got := sdkerrors.Op(err); got != "mcp.authenticate" {
				t.Errorf("op = %q, want mcp.authenticate (err %v)", got, err)
			}
			if strings.Contains(err.Error(), password) {
				t.Error("the error text contains the password")
			}
		})
	}
}
