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

package iam

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestRevokeSessionRefreshForBearer_OnlyTheBearersOwnSession proves a logout
// revokes a session refresh credential only for the bearer of the same
// tenant, subject and session: another tenant, subject or session, a missing
// bearer session, an access token and an unknown value are refused and revoke
// nothing, and a retried logout of a revoked credential succeeds.
func TestRevokeSessionRefreshForBearer_OnlyTheBearersOwnSession(t *testing.T) {
	provider, storage := newSessionRefreshProvider(t, 15*time.Minute, time.Hour)
	ctx := context.Background()
	opts := loginSession()
	opts.Session.SessionID = "sid-logout"
	value, _, err := provider.IssueSessionRefresh(ctx, opts)
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}
	own := &Claims{TenantID: "acme", Subject: "user-42", SessionID: "sid-logout"}

	var refused *SessionLogoutRefusedError
	for name, call := range map[string]func() error{
		"another tenant": func() error {
			return provider.RevokeSessionRefreshForBearer(ctx, value, &Claims{TenantID: "globex", Subject: "user-42", SessionID: "sid-logout"})
		},
		"another subject": func() error {
			return provider.RevokeSessionRefreshForBearer(ctx, value, &Claims{TenantID: "acme", Subject: "user-43", SessionID: "sid-logout"})
		},
		"another session": func() error {
			return provider.RevokeSessionRefreshForBearer(ctx, value, &Claims{TenantID: "acme", Subject: "user-42", SessionID: "sid-other"})
		},
		"no bearer session": func() error {
			return provider.RevokeSessionRefreshForBearer(ctx, value, &Claims{TenantID: "acme", Subject: "user-42"})
		},
		"no bearer":          func() error { return provider.RevokeSessionRefreshForBearer(ctx, value, nil) },
		"unknown credential": func() error { return provider.RevokeSessionRefreshForBearer(ctx, "never-issued", own) },
	} {
		if err := call(); !errors.As(err, &refused) {
			t.Errorf("%s: err = %v, want SessionLogoutRefusedError", name, err)
		}
	}
	stored, err := storage.GetTokenByValue(ctx, value)
	if err != nil {
		t.Fatalf("GetTokenByValue: %v", err)
	}
	if stored.Revoked {
		t.Fatal("a refused logout revoked the refresh credential")
	}

	if err := provider.RevokeSessionRefreshForBearer(ctx, value, own); err != nil {
		t.Fatalf("own session logout: %v", err)
	}
	stored, err = storage.GetTokenByValue(ctx, value)
	if err != nil {
		t.Fatalf("GetTokenByValue: %v", err)
	}
	if !stored.Revoked {
		t.Fatal("the bearer's own refresh credential was not revoked")
	}
	if err := provider.RevokeSessionRefreshForBearer(ctx, value, own); err != nil {
		t.Fatalf("retried logout: %v", err)
	}
}
