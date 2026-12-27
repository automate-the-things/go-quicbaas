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

//go:build integration

package helpers

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/credentials"

	"github.com/jeremyhahn/go-quicbaas/test/integration/dataplane"
)

// systemAdminBearer is one system-admin bearer and the instant it stops
// being presented.
type systemAdminBearer struct {
	token  string
	expiry time.Time
}

// systemAdminBearerCache memoises the fixture system admin's bearer per REST
// base URL, so a client that sends it on every call logs in once per bearer
// lifetime rather than once per call.
type systemAdminBearerCache struct {
	mu      sync.Mutex
	bearers map[string]systemAdminBearer
	// loginURLs maps a base URL to the REST endpoint that logs in for it,
	// when that is another node of its cluster.
	loginURLs map[string]string
}

// systemAdminBearers holds the system-admin bearers of this suite process.
var systemAdminBearers = &systemAdminBearerCache{bearers: map[string]systemAdminBearer{}}

// bearer returns the cached bearer for baseURL, logging in with the fixture
// system-admin certificate when there is none or it has expired.
func (c *systemAdminBearerCache) bearer(ctx context.Context, baseURL string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cached, ok := c.bearers[baseURL]; ok && pivCachedTokenUsable(pivCachedToken{Bearer: cached.token, ExpiresAt: cached.expiry}, time.Now()) {
		return cached.token, nil
	}
	loginURL := baseURL
	if other, ok := c.loginURLs[baseURL]; ok {
		loginURL = other
	}
	token, expiry, err := AuthPIVSession(ctx, loginURL, "", "", "")
	if err != nil {
		return "", err
	}
	c.bearers[baseURL] = systemAdminBearer{token: token, expiry: expiry}
	return token, nil
}

// LoginSystemAdminAt has the system admin log in at loginURL for every REST
// endpoint of the suite's cluster, for a run in which the first one is
// stopped. Every node verifies a bearer any other node issued.
func LoginSystemAdminAt(loginURL string) {
	systemAdminBearers.mu.Lock()
	defer systemAdminBearers.mu.Unlock()
	urls := make(map[string]string, len(GetRESTEndpoints()))
	for _, endpoint := range GetRESTEndpoints() {
		urls[endpoint] = loginURL
	}
	systemAdminBearers.loginURLs = urls
}

// systemAdminTokenSource logs in at baseURL up front, so a login failure
// surfaces with its cause rather than later as a refused call, and then
// refreshes the bearer on demand.
func systemAdminTokenSource(ctx context.Context, baseURL string) (dataplane.TokenSource, error) {
	if _, err := systemAdminBearers.bearer(ctx, baseURL); err != nil {
		return nil, err
	}
	return func(ctx context.Context) (string, error) {
		return systemAdminBearers.bearer(ctx, baseURL)
	}, nil
}

// SystemAdminGRPCCredentials returns per-RPC credentials that send the
// fixture system admin's bearer of the first REST endpoint's cluster on every
// gRPC call. Only a suite whose calls need the cluster-wide admin grants
// (cluster membership, status, rebalancing) acts as this principal; a suite
// that reads or writes tenant data uses the tenant operator instead.
func SystemAdminGRPCCredentials(t *testing.T) credentials.PerRPCCredentials {
	t.Helper()
	return SystemAdminGRPCCredentialsAt(t, GetRESTEndpoints()[0])
}

// SystemAdminGRPCCredentialsAt is SystemAdminGRPCCredentials with the bearer
// logged in at loginURL, a node's REST endpoint.
func SystemAdminGRPCCredentialsAt(t *testing.T, loginURL string) credentials.PerRPCCredentials {
	t.Helper()
	source, err := systemAdminTokenSource(context.Background(), loginURL)
	if err != nil {
		t.Fatalf("system admin token source: %v", err)
	}
	creds, err := dataplane.NewBearerCredentials(source)
	if err != nil {
		t.Fatalf("system admin gRPC credentials: %v", err)
	}
	return creds
}

// NewSystemAdminHTTPClient returns NewHTTPClient's client with every request
// carrying the fixture system admin's bearer of the first REST endpoint's
// cluster. The same restriction as SystemAdminGRPCCredentials applies.
func NewSystemAdminHTTPClient(t *testing.T, timeout time.Duration) *http.Client {
	t.Helper()
	client, err := SystemAdminHTTPClient(context.Background(), timeout)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// SystemAdminHTTPClient is NewSystemAdminHTTPClient for code with no test to
// fail, such as a client built on its first request.
func SystemAdminHTTPClient(ctx context.Context, timeout time.Duration) (*http.Client, error) {
	source, err := systemAdminTokenSource(ctx, GetRESTEndpoints()[0])
	if err != nil {
		return nil, fmt.Errorf("system admin token source: %w", err)
	}
	client := NewHTTPClient(timeout)
	transport, err := dataplane.NewBearerTransport(source, client.Transport)
	if err != nil {
		return nil, fmt.Errorf("system admin HTTP client: %w", err)
	}
	client.Transport = transport
	return client, nil
}

// SystemAdminBearer returns the fixture system admin's bearer for the first
// REST endpoint's cluster, or fails the test.
func SystemAdminBearer(t *testing.T) string {
	t.Helper()
	bearer, err := systemAdminBearers.bearer(t.Context(), GetRESTEndpoints()[0])
	if err != nil {
		t.Fatalf("system admin bearer: %v", err)
	}
	return bearer
}
