//go:build mcp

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

package server

import (
	"context"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
)

// mcpGrantRecordingAuthorizer records the one decision it is asked for and
// returns err.
type mcpGrantRecordingAuthorizer struct {
	calls    int
	ctx      context.Context
	identity *qrdbsdk.Identity
	resource string
	action   string
	err      error
}

func (r *mcpGrantRecordingAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	r.calls++
	r.ctx = ctx
	r.identity = identity
	r.resource = resource
	r.action = action
	return r.err
}

func TestMCPCallerGrantAuthorizer_NoNodeFailsClosed(t *testing.T) {
	authz := &mcpCallerGrantAuthorizer{server: &Server{}}
	err := authz.Authorize(context.Background(), &qrdbsdk.Identity{Subject: "u"}, "roles", "assign")
	var unavailable *mcpapi.CallerGrantAuthorizerUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("Authorize = %v, want CallerGrantAuthorizerUnavailableError before the node exists", err)
	}
}

func TestMCPCallerGrantAuthorizer_DelegatesVerbatim(t *testing.T) {
	inner := &mcpGrantRecordingAuthorizer{}
	s := &Server{}
	var a qrdbsdk.Authorizer = inner
	s.nodeAuthorizer.Store(&a)
	authz := &mcpCallerGrantAuthorizer{server: s}

	ctx := qrdbsdk.ContextWithTenant(context.Background(), "acme")
	identity := &qrdbsdk.Identity{Subject: "admin", TenantID: "acme"}

	if err := authz.Authorize(ctx, identity, "roles", "assign"); err != nil {
		t.Fatalf("Authorize = %v, want the node authorizer's nil", err)
	}
	if inner.calls != 1 {
		t.Fatalf("node authorizer called %d times, want 1", inner.calls)
	}
	if inner.identity != identity {
		t.Fatalf("node authorizer received identity %+v, want the caller's own %+v", inner.identity, identity)
	}
	if inner.resource != "roles" || inner.action != "assign" {
		t.Fatalf("node authorizer received %s:%s, want roles:assign", inner.resource, inner.action)
	}
	if got, ok := qrdbsdk.TenantFromContext(inner.ctx); !ok || got != "acme" {
		t.Fatalf("node authorizer received tenant %q (bound=%v), want the bound acme", got, ok)
	}
}

func TestMCPCallerGrantAuthorizer_DenialPassesThrough(t *testing.T) {
	denied := errors.New("denied")
	inner := &mcpGrantRecordingAuthorizer{err: denied}
	s := &Server{}
	var a qrdbsdk.Authorizer = inner
	s.nodeAuthorizer.Store(&a)
	authz := &mcpCallerGrantAuthorizer{server: s}

	err := authz.Authorize(context.Background(), &qrdbsdk.Identity{Subject: "u"}, "roles", "assign")
	if !errors.Is(err, denied) {
		t.Fatalf("Authorize = %v, want the node authorizer's denial", err)
	}
}
