//go:build rest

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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// guardTestCalls are the two ways a request leaves the client: doRequest and
// the event stream of a prefix watch.
var guardTestCalls = map[string]func(*RESTClient) error{
	"request": func(c *RESTClient) error {
		_, err := c.StoreSecret(context.Background(), &service.StoreSecretRequest{Name: "app/key", Data: []byte("v")})
		return err
	},
	"watch": func(c *RESTClient) error {
		_, err := c.WatchSecretsByPrefix(context.Background(), &service.WatchSecretsRequest{Prefix: "app/"})
		return err
	},
}

func newGuardTestClient(t *testing.T, baseURL string, opts ...ClientOption) *RESTClient {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stderr"})
	require.NoError(t, err)
	client, err := NewRESTClient(baseURL, log, opts...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// requestCounter counts the requests that reach a server.
func requestCounter(n *atomic.Int32) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	})
}

// TestRESTClient_PlaintextGuardRefusesTokenOverHTTP: a client with a token
// sends nothing to an http URL.
func TestRESTClient_PlaintextGuardRefusesTokenOverHTTP(t *testing.T) {
	for name, call := range guardTestCalls {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(requestCounter(&requests))
			defer server.Close()

			err := call(newGuardTestClient(t, server.URL, WithAuthToken("session-token")))
			assert.ErrorIs(t, err, errPlaintextToken)
			assert.Zero(t, requests.Load(), "requests that reached the server")
		})
	}
}

// TestRESTClient_PlaintextGuardRefusesRedirect: a request with a token
// follows no redirect to http or to another port.
func TestRESTClient_PlaintextGuardRefusesRedirect(t *testing.T) {
	targets := map[string]func(http.Handler) *httptest.Server{
		"to http":            httptest.NewServer,
		"to another address": httptest.NewTLSServer,
	}
	for targetName, newTarget := range targets {
		for callName, call := range guardTestCalls {
			t.Run(targetName+"/"+callName, func(t *testing.T) {
				var requests atomic.Int32
				target := newTarget(requestCounter(&requests))
				defer target.Close()
				server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
				}))
				defer server.Close()

				err := call(newGuardTestClient(t, server.URL, WithHTTPClient(server.Client()), WithAuthToken("session-token")))
				assert.ErrorIs(t, err, transport.ErrInsecureRedirect)
				assert.Zero(t, requests.Load(), "requests that reached the second server")
			})
		}
	}
}

// TestRESTClient_PlaintextGuardAllowsHTTPWithoutToken: a request without a
// credential goes out over http.
func TestRESTClient_PlaintextGuardAllowsHTTPWithoutToken(t *testing.T) {
	for name, call := range guardTestCalls {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(requestCounter(&requests))
			defer server.Close()

			assert.NoError(t, call(newGuardTestClient(t, server.URL)))
			assert.EqualValues(t, 1, requests.Load(), "requests that reached the server")
		})
	}
}

// idleCountingTransport counts the calls of CloseIdleConnections.
type idleCountingTransport struct {
	http.RoundTripper
	closed int
}

func (i *idleCountingTransport) CloseIdleConnections() { i.closed++ }

// TestRESTClient_PlaintextGuardKeepsSuppliedClient: the client given to
// WithHTTPClient is not changed, and its redirect policy still runs.
func TestRESTClient_PlaintextGuardKeepsSuppliedClient(t *testing.T) {
	server := httptest.NewTLSServer(http.RedirectHandler("/again", http.StatusTemporaryRedirect))
	defer server.Close()

	supplied := server.Client()
	base := supplied.Transport
	policyCalls := 0
	supplied.CheckRedirect = func(*http.Request, []*http.Request) error {
		policyCalls++
		return assert.AnError
	}

	client := newGuardTestClient(t, server.URL, WithHTTPClient(supplied), WithAuthToken("session-token"))
	assert.Same(t, base, supplied.Transport, "the supplied client's transport")
	require.ErrorIs(t, supplied.CheckRedirect(nil, nil), assert.AnError, "the supplied client's redirect policy")
	policyCalls = 0

	assert.ErrorIs(t, guardTestCalls["request"](client), assert.AnError)
	assert.Equal(t, 1, policyCalls, "calls of the supplied redirect policy")
}

// TestRESTClient_PlaintextGuardCloseReachesTransport: Close closes the idle
// connections of the transport under the guard.
func TestRESTClient_PlaintextGuardCloseReachesTransport(t *testing.T) {
	base := &idleCountingTransport{RoundTripper: http.DefaultTransport}
	client := newGuardTestClient(t, "https://localhost:8443", WithHTTPClient(&http.Client{Transport: base}))
	require.NoError(t, client.Close())
	assert.Equal(t, 1, base.closed)
}
