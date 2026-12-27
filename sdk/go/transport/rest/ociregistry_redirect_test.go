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

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/images"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// A registry redirect to another origin never carries the registry
// session, attestation evidence or authorization to that origin.
func TestOCIRegistryHandler_RefusesCrossOriginRedirect(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()

	var sameOriginHits atomic.Int32
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/team/app/blobs/sha256:abc":
			http.Redirect(w, r, other.URL+"/blob", http.StatusTemporaryRedirect)
		case "/v2/team/app/blobs/sha256:def":
			http.Redirect(w, r, "/v2/team/app/blobs/sha256:moved", http.StatusTemporaryRedirect)
		case "/v2/team/app/blobs/sha256:moved":
			if r.Header.Get("X-Registry-Session") == "s1" {
				sameOriginHits.Add(1)
			}
			_, _ = w.Write([]byte("blob"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer reg.Close()

	tr, err := New(&transport.Config{Address: reg.URL, MaxRetries: 0})
	require.NoError(t, err)

	hc := &http.Client{Transport: images.NewExchangeRoundTripper(tr)}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		images.ExchangeBaseURL+"/v2/team/app/blobs/sha256:abc", nil)
	require.NoError(t, err)
	req.Header.Set("X-Registry-Session", "s1")
	req.Header.Set("X-Attestation-Evidence", "e1")
	req.Header.Set("Authorization", "Bearer t1")
	resp, err := hc.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err)
	require.Zero(t, elsewhere.Load(), "credentials followed a redirect to another origin")

	// A redirect within the registry's origin is still followed.
	req, err = http.NewRequestWithContext(context.Background(), http.MethodGet,
		images.ExchangeBaseURL+"/v2/team/app/blobs/sha256:def", nil)
	require.NoError(t, err)
	req.Header.Set("X-Registry-Session", "s1")
	resp, err = hc.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, int32(1), sameOriginHits.Load())
}
