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

// authenticate_error_test.go pins that a password login over MCP is refused by the client itself: the
// caller gets the SDK's typed error and the server gets no request.

package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

func TestPasswordLogin_IsUnsupportedAndSendsNoRequest(t *testing.T) {
	const password = "correct-horse-battery"

	kvGet := func(tr *Transport) error {
		_, err := tr.Request(context.Background(), "quicbaas.KV", "Get", map[string]interface{}{"id": 1})
		return err
	}
	tests := []struct {
		name string
		opts []Option
		call func(*Transport) error
	}{
		{"first call of a transport with credentials", []Option{WithCredentials("alice", password)}, kvGet},
		{"credentials allowed over plain http", []Option{WithCredentials("alice", password), WithInsecurePlaintextCredentials()}, kvGet},
		{"user name without a password", []Option{WithCredentials("alice", "")}, kvGet},
		{"login verb", nil, func(tr *Transport) error {
			_, err := tr.Request(context.Background(), "quicbaas.Auth", "Login",
				&service.ExtendedLoginRequest{Username: "alice"})
			return err
		}},
		{"login verb with a token", []Option{WithAuthToken("tok-123"), WithInsecurePlaintextCredentials()}, func(tr *Transport) error {
			_, err := tr.Request(context.Background(), "quicbaas.Auth", "Login",
				&service.ExtendedLoginRequest{Username: "alice"})
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer srv.Close()

			tr, err := New(&sdktransport.Config{Address: srv.URL, Timeout: 5 * time.Second,
				MaxRetries: 3, RetryBackoff: time.Millisecond}, tt.opts...)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			defer func() { _ = tr.Close() }()

			err = tt.call(tr)
			if !sdkerrors.IsPasswordLoginUnsupported(err) {
				t.Fatalf("err = %v, want a PasswordLoginUnsupportedError", err)
			}
			if !sdkerrors.IsUnimplemented(err) {
				t.Errorf("code = %v, want Unimplemented", sdkerrors.Code(err))
			}
			if got := sdkerrors.Op(err); got != "mcp.authenticate" {
				t.Errorf("op = %q, want mcp.authenticate (err %v)", got, err)
			}
			for _, hint := range []string{"not supported by the MCP transport", "gRPC", "REST"} {
				if !strings.Contains(err.Error(), hint) {
					t.Errorf("err = %q, want it to contain %q", err, hint)
				}
			}
			if strings.Contains(err.Error(), password) {
				t.Error("the error text contains the password")
			}
			if n := requests.Load(); n != 0 {
				t.Errorf("the server received %d requests, want 0", n)
			}
		})
	}
}
