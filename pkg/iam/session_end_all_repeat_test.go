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

// A logout-all that fails after it moved the account's generation on refuses
// every earlier token, so the caller signs in again. The repeated call with the
// new login ends what the failed one left.
func TestEndUserSessions_FailedCallIsRepeatedWithANewLogin(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"first listing", "record"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
			records := &failingDeleteRecords{fakeSessionRecords: newFakeSessionRecords(), failed: step != "record"}
			records.add("acme.sid-old", "acme", refreshUserID)
			oldAccess, oldRefresh := endLogin(t, provider, "sid-old")
			provider.tokenService.storage = &failOneStepStorage{MemoryStorage: memory, fails: func(at, _ string) bool { return at == step }}
			ender := NewSessionEnder(provider, records)

			if _, err := ender.EndUserSessions(ctx, "acme", refreshUserID); !errors.Is(err, errRevokeOnce) && !errors.Is(err, errDeleteOnce) {
				t.Fatalf("err = %v, want the failed step", err)
			}
			requireEnded(t, provider, "the login from before the failed call", oldAccess, oldRefresh)
			if !records.has("acme.sid-old") {
				t.Fatal("the failed call deleted the record")
			}

			newAccess, newRefresh := endLogin(t, provider, "sid-new")
			records.add("acme.sid-new", "acme", refreshUserID)
			if _, err := provider.ValidateAccessToken(ctx, newAccess); err != nil {
				t.Fatalf("the login after the failed call is refused: %v", err)
			}
			if _, err := ender.EndUserSessions(ctx, "acme", refreshUserID); err != nil {
				t.Fatalf("the repeated call: %v", err)
			}
			requireEnded(t, provider, "the new login after the repeated call", newAccess, newRefresh)
			tokens, err := memory.ListTokensByOwner(ctx, "acme", refreshUserID)
			if err != nil {
				t.Fatalf("ListTokensByOwner: %v", err)
			}
			for _, token := range tokens {
				if !token.Revoked {
					t.Errorf("the %s %s is not revoked", token.TokenType, token.JTI)
				}
			}
			if ids, err := records.ListSessionIDs(ctx, "acme", refreshUserID); err != nil || len(ids) != 0 {
				t.Errorf("records after the repeated call = %v, %v, want none", ids, err)
			}
		})
	}
}
