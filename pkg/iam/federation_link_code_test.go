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
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	linkFixtureCode  = "callback-code-1"
	linkFixtureToken = "issued-access-token-1"
)

// newLinkCodeProvider serves a token endpoint that issues linkFixtureToken
// only for linkFixtureCode, and a userinfo endpoint that answers claims only
// for that issued token. It answers the server and the userinfo hit count.
func newLinkCodeProvider(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var userinfoHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil || r.PostForm.Get("code") != linkFixtureCode {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"` + linkFixtureToken + `","token_type":"Bearer","expires_in":3600}`))
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		userinfoHits.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+linkFixtureToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sub":"ext-code-1","email":"a@example.com","email_verified":true}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &userinfoHits
}

// TestLinkAccountWithCode_ExchangesCodeBeforeClaims checks that a callback
// code is exchanged at the token endpoint and the claims come from the issued
// token: the code itself, sent to userinfo as a bearer token, is refused.
func TestLinkAccountWithCode_ExchangesCodeBeforeClaims(t *testing.T) {
	ctx := context.Background()
	srv, userinfoHits := newLinkCodeProvider(t)

	links := NewMemoryFederationStorage()
	providers := NewMemoryProviderStorage()
	manager, identityStore, _ := newKeyTestManager(t, providers, links)
	var _ FederationCodeLinker = manager

	provider := createTestProvider("tenant1", "okta")
	provider.ID = "provider-code"
	provider.AuthURL = srv.URL + "/authorize"
	provider.TokenURL = srv.URL + "/token"
	provider.UserInfoURL = srv.URL + "/userinfo"
	provider.ApplyDefaults()
	persistTestProvider(t, providers, provider)

	alice, err := identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{Lifecycle: LifecycleActive, ID: "user-a", Email: "a@example.com", Username: "user-a"})
	require.NoError(t, err)

	t.Run("the code is not a bearer token", func(t *testing.T) {
		require.Error(t, manager.LinkAccount(ctx, alice.ID, "tenant1", provider.ID, linkFixtureCode),
			"userinfo refuses the callback code as an access token")
	})

	t.Run("a code the provider refuses links nothing", func(t *testing.T) {
		before := userinfoHits.Load()
		err := manager.LinkAccountWithCode(ctx, alice.ID, "tenant1", provider.ID, "wrong-code")
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrOIDCTokenExchangeFailed)
		assert.Equal(t, before, userinfoHits.Load(), "no claims are fetched without an issued token")
	})

	t.Run("a valid code links the subject of the issued token", func(t *testing.T) {
		require.NoError(t, manager.LinkAccountWithCode(ctx, alice.ID, "tenant1", provider.ID, linkFixtureCode))
		got, err := links.GetLinkByExternal(ctx, provider.ID, "ext-code-1")
		require.NoError(t, err)
		assert.Equal(t, alice.ID, got.UserID)
	})

	t.Run("an empty code is refused", func(t *testing.T) {
		require.Error(t, manager.LinkAccountWithCode(ctx, alice.ID, "tenant1", provider.ID, ""))
	})
}

// TestLinkAccountWithCode_DisabledLinkingExchangesNothing checks that the
// linking refusals come before the exchange, so a refused link spends no code.
func TestLinkAccountWithCode_DisabledLinkingExchangesNothing(t *testing.T) {
	ctx := context.Background()
	var tokenHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		tokenHits.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)

	providers := NewMemoryProviderStorage()
	manager, identityStore, _ := newKeyTestManager(t, providers, NewMemoryFederationStorage())
	provider := createTestProvider("tenant1", "okta")
	provider.ID = "provider-nolink"
	provider.TokenURL = srv.URL
	provider.AllowLinking = false
	provider.ApplyDefaults()
	persistTestProvider(t, providers, provider)

	alice, err := identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{Lifecycle: LifecycleActive, ID: "user-a", Email: "a@example.com", Username: "user-a"})
	require.NoError(t, err)

	err = manager.LinkAccountWithCode(ctx, alice.ID, "tenant1", provider.ID, linkFixtureCode)
	assert.ErrorIs(t, err, ErrAccountLinkingDisabled)
	assert.Zero(t, tokenHits.Load())
}
