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

// TestRefreshSession_UnknownCredentialIsTyped pins the typed signal a caller
// fronting another issuer's refresh route relies on: a credential this
// provider never issued is a SessionRefreshUnknownTokenError, still a
// SessionRefreshRejectedError, and a credential it issued but refuses is not
// "unknown" (go-quicbaas#1665).
func TestRefreshSession_UnknownCredentialIsTyped(t *testing.T) {
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, time.Hour)
	ctx := context.Background()

	t.Run("never issued", func(t *testing.T) {
		_, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: "never-issued-test"})
		var unknown *SessionRefreshUnknownTokenError
		if !errors.As(err, &unknown) {
			t.Fatalf("error = %v, want SessionRefreshUnknownTokenError", err)
		}
		var rejected *SessionRefreshRejectedError
		if !errors.As(err, &rejected) {
			t.Fatalf("error = %v, want it to unwrap to SessionRefreshRejectedError", err)
		}
	})

	t.Run("issued then rotated", func(t *testing.T) {
		value, _, err := provider.IssueSessionRefresh(ctx, loginSession())
		if err != nil {
			t.Fatalf("IssueSessionRefresh: %v", err)
		}
		if _, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value}); err != nil {
			t.Fatalf("first RefreshSession: %v", err)
		}
		_, err = provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value})
		var unknown *SessionRefreshUnknownTokenError
		if errors.As(err, &unknown) {
			t.Fatalf("a rotated credential this provider issued must not be unknown: %v", err)
		}
		var rejected *SessionRefreshRejectedError
		if !errors.As(err, &rejected) {
			t.Fatalf("error = %v, want SessionRefreshRejectedError", err)
		}
	})

	t.Run("nil rejection", func(t *testing.T) {
		err := &SessionRefreshUnknownTokenError{}
		if err.Error() == "" {
			t.Fatal("empty error text")
		}
		if err.Unwrap() != nil {
			t.Fatal("a nil rejection must unwrap to nil")
		}
	})
}
