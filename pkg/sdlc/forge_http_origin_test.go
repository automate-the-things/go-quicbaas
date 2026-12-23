// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package sdlc

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// TestForgeHTTP_EndpointOverrideStaysOnTheForgeOrigin proves an endpoint
// override on another origin is refused before any request, so the token is
// never sent there, while one on the base URL's own origin is sent.
func TestForgeHTTP_EndpointOverrideStaysOnTheForgeOrigin(t *testing.T) {
	var ownHits, otherHits atomic.Int32
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		ownHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer own.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHits.Add(1)
		if r.Header.Get("Authorization") != "" {
			t.Errorf("the token reached another origin")
		}
	}))
	defer other.Close()

	tokenAsked := 0
	h, err := newForgeHTTP(ForgeGitHub, githubDialect, forgeHTTPConfig{
		baseURL: own.URL + "/api/v3",
		tokenFunc: func(context.Context) (string, error) {
			tokenAsked++
			return "secret-token", nil
		},
		client: own.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	for _, endpoint := range []string{other.URL + "/graphql", "//" + other.Listener.Addr().String() + "/graphql", "/graphql"} {
		var out map[string]any
		err := h.do(ctx, forgeRequest{method: http.MethodPost, path: "/graphql", endpoint: endpoint,
			body: map[string]any{}, out: &out, operation: "github.GraphQLRead"})
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("endpoint %q: err = %v, want ErrInvalidInput", endpoint, err)
		}
	}
	if otherHits.Load() != 0 || ownHits.Load() != 0 || tokenAsked != 0 {
		t.Fatalf("hits own=%d other=%d tokens=%d, want nothing sent and no token resolved", ownHits.Load(), otherHits.Load(), tokenAsked)
	}

	var out map[string]any
	if err := h.do(ctx, forgeRequest{method: http.MethodPost, path: "/graphql", endpoint: githubGraphQLEndpoint(own.URL + "/api/v3"),
		body: map[string]any{}, out: &out, operation: "github.GraphQLRead"}); err != nil {
		t.Fatalf("same-origin endpoint: %v", err)
	}
	if ownHits.Load() != 1 {
		t.Fatalf("own hits = %d, want the same-origin endpoint sent", ownHits.Load())
	}
}
