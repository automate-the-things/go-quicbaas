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

// unauthorized_test.go pins that an MCP request refused with HTTP 401 reads
// as sdkerrors.IsUnauthorized, as on the other transports, while the mcp-go
// sentinel stays reachable; other refusal statuses do not read as 401.

package mcp

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	mcpclienttransport "github.com/mark3labs/mcp-go/client/transport"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

func callRPCAgainstStatus(t *testing.T, status int) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, http.StatusText(status), status)
	}))
	t.Cleanup(srv.Close)
	tr, err := New(&sdktransport.Config{Address: srv.URL, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	_, err = tr.CallRPC(context.Background(), "tools/list", nil)
	if err == nil {
		t.Fatalf("CallRPC against HTTP %d: err = nil, want an error", status)
	}
	return err
}

func TestCallRPC_HTTP401IsUnauthorized(t *testing.T) {
	err := callRPCAgainstStatus(t, http.StatusUnauthorized)
	if !sdkerrors.IsUnauthorized(err) {
		t.Fatalf("code = %v, want %v (err %v)", sdkerrors.Code(err), sdkerrors.CodeUnauthorized, err)
	}
	if !stderrors.Is(err, mcpclienttransport.ErrAuthorizationRequired) {
		t.Errorf("errors.Is(err, ErrAuthorizationRequired) = false (err %v)", err)
	}
	var authErr *mcpclienttransport.AuthorizationRequiredError
	if !stderrors.As(err, &authErr) {
		t.Errorf("errors.As(err, *AuthorizationRequiredError) = false (err %v)", err)
	}
}

func TestConvertHTTPError_LegacyUnauthorizedSentinel(t *testing.T) {
	tr := &Transport{}
	err := tr.convertHTTPError(mcpclienttransport.ErrUnauthorized, "op")
	if !sdkerrors.IsUnauthorized(err) {
		t.Fatalf("code = %v, want %v", sdkerrors.Code(err), sdkerrors.CodeUnauthorized)
	}
	if !stderrors.Is(err, mcpclienttransport.ErrUnauthorized) {
		t.Error("errors.Is(err, ErrUnauthorized) = false")
	}
}

func TestCallRPC_OtherStatusesAreNotUnauthorized(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError, http.StatusBadGateway} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			err := callRPCAgainstStatus(t, status)
			if sdkerrors.IsUnauthorized(err) {
				t.Fatalf("HTTP %d reads as unauthorized (err %v)", status, err)
			}
		})
	}
}

// requestAgainstStatus makes the first Request of a transport against a server
// that answers every call with status, so the refusal lands in session setup.
func requestAgainstStatus(t *testing.T, status int) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, http.StatusText(status), status)
	}))
	t.Cleanup(srv.Close)
	tr, err := New(&sdktransport.Config{Address: srv.URL, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	_, err = tr.Request(context.Background(), "quicbaas.KV", "Get", map[string]interface{}{"key": "k"})
	if err == nil {
		t.Fatalf("Request against HTTP %d: err = nil, want an error", status)
	}
	var initErr *InitializationError
	if !stderrors.As(err, &initErr) {
		t.Fatalf("errors.As(err, *InitializationError) = false (err %v)", err)
	}
	return err
}

func TestSessionStart_HTTP401IsUnauthorized(t *testing.T) {
	err := requestAgainstStatus(t, http.StatusUnauthorized)
	if !sdkerrors.IsUnauthorized(err) {
		t.Fatalf("code = %v, want %v (err %v)", sdkerrors.Code(err), sdkerrors.CodeUnauthorized, err)
	}
	if !stderrors.Is(err, mcpclienttransport.ErrAuthorizationRequired) {
		t.Errorf("errors.Is(err, ErrAuthorizationRequired) = false (err %v)", err)
	}
	var authErr *mcpclienttransport.AuthorizationRequiredError
	if !stderrors.As(err, &authErr) {
		t.Errorf("errors.As(err, *AuthorizationRequiredError) = false (err %v)", err)
	}
}

func TestSessionStart_OtherStatusesAreNotUnauthorized(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError, http.StatusBadGateway} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			err := requestAgainstStatus(t, status)
			if sdkerrors.IsUnauthorized(err) {
				t.Fatalf("HTTP %d reads as unauthorized (err %v)", status, err)
			}
		})
	}
}
