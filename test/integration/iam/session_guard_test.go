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
// +build integration

package iam_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// =============================================================================
// The session plane a UI route guard calls, proven on a live node (row #1666,
// slice 1, docs/plans/1666.md).
//
// quicbaas-console's route guard asks this node two things: is this bearer a
// live session (POST /api/v1/iam/validate), and end this session (POST
// /api/v1/iam/logout). The SPA bundle it guards is served from /ui/*, which
// must render before the caller holds a bearer. These tests drive each of
// those against the real node of setupTestCluster with a bearer minted by a
// real PIV login, and the refusals beside each acceptance, so a router that
// authenticated nothing would fail them.
// =============================================================================

const (
	sessionGuardValidatePath = "/api/v1/iam/validate"
	sessionGuardLogoutPath   = "/api/v1/iam/logout"
	// sessionGuardProtectedPath is a route that needs an authenticated caller
	// and that the PIV login's bearer is answered 200 on
	// (TestSessionRefreshEndToEnd).
	sessionGuardProtectedPath = "/api/v1/tenants"
)

// sessionGuardRevocationWait bounds how long a logout may take to reach the
// request path. The platform validator caches a positive liveness result for
// security.liveness_cache_ttl (unset on the integration node, so the default),
// so a bearer checked just before logout may pass for up to that long.
const sessionGuardRevocationWait = config.DefaultLivenessCacheTTL + 15*time.Second

// sessionGuardRequest sends method path to the node with bearer in the
// Authorization header, or with no Authorization header when bearer is empty,
// and returns the status, the response headers and the body.
func sessionGuardRequest(t *testing.T, cluster *testCluster, method, path, bearer string) (int, http.Header, string) {
	t.Helper()

	req, err := http.NewRequest(method, cluster.httpEndpoint+path, nil)
	require.NoError(t, err, "build %s %s", method, path)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}

	resp, err := cluster.client.Do(req)
	require.NoError(t, err, "%s %s", method, path)
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err, "read %s %s body", method, path)
	return resp.StatusCode, resp.Header, string(body)
}

// validateVerdict is the body of a 200 answer at POST /api/v1/iam/validate.
type validateVerdict struct {
	Valid    bool   `json:"valid"`
	UserID   string `json:"user_id"`
	TenantID string `json:"tenant_id"`
}

// requireBearerValid asserts that the node answers bearer 200 at validate and
// that the body says the session is valid: the handler answers 200 with
// {"valid":false} for a token it rejects, so the status alone proves nothing.
func requireBearerValid(t *testing.T, cluster *testCluster, bearer string) validateVerdict {
	t.Helper()

	status, _, body := sessionGuardRequest(t, cluster, http.MethodPost, sessionGuardValidatePath, bearer)
	require.Equal(t, http.StatusOK, status, "validate refused the minted bearer: %s", body)

	var verdict validateVerdict
	require.NoError(t, json.Unmarshal([]byte(body), &verdict), "decode validate body: %s", body)
	require.True(t, verdict.Valid, "validate answered the minted bearer as not valid: %s", body)
	require.NotEmpty(t, verdict.UserID, "validate named no user for the minted bearer: %s", body)
	return verdict
}

// tamperedBearer returns bearer with one character of its signature (or, for
// an opaque bearer, of its middle) changed, so it is the node's own bearer
// with a signature the node never made.
func tamperedBearer(t *testing.T, bearer string) string {
	t.Helper()
	require.Greater(t, len(bearer), 8, "bearer too short to tamper with")

	i := len(bearer) / 2
	if dot := strings.LastIndex(bearer, "."); dot >= 0 && dot < len(bearer)-2 {
		i = dot + 1 + (len(bearer)-dot-1)/2
	}
	swap := byte('A')
	if bearer[i] == 'A' {
		swap = 'B'
	}
	return bearer[:i] + string(swap) + bearer[i+1:]
}

// TestSessionGuard_MintedBearerValidates proves the guard's "is this a live
// session" question is answered yes for a bearer this node minted at login.
func TestSessionGuard_MintedBearerValidates(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	login := pivLoginSession(t, cluster)

	requireBearerValid(t, cluster, login.AccessToken)
}

// TestSessionGuard_ForgedOrAbsentBearerRefused proves validate and logout are
// gated: a bearer this node did not mint, and no bearer at all, are each
// answered 401 at both, never a 200 an unguarded route would give.
func TestSessionGuard_ForgedOrAbsentBearerRefused(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	login := pivLoginSession(t, cluster)
	// The same node accepts its own bearer, so a 401 below is the guard
	// refusing the credential, not the route being unreachable.
	requireBearerValid(t, cluster, login.AccessToken)

	cases := []struct {
		name   string
		bearer string
	}{
		{name: "tampered copy of a minted bearer", bearer: tamperedBearer(t, login.AccessToken)},
		{name: "opaque bearer the node never minted", bearer: "forged-session-bearer-not-minted-by-this-node"},
		{name: "no bearer", bearer: ""},
	}

	for _, tc := range cases {
		for _, path := range []string{sessionGuardValidatePath, sessionGuardLogoutPath} {
			t.Run(tc.name+" at "+path, func(t *testing.T) {
				status, _, body := sessionGuardRequest(t, cluster, http.MethodPost, path, tc.bearer)
				assert.Equal(t, http.StatusUnauthorized, status,
					"POST %s with %s: want 401, body: %s", path, tc.name, body)
			})
		}
	}

	// Logout with a forged bearer must not have ended the real session.
	requireBearerValid(t, cluster, login.AccessToken)
}

// TestSessionGuard_LogoutRevokesBearer proves logout ends the session: the
// bearer that validated and opened a protected route before logout is refused
// at both afterwards.
func TestSessionGuard_LogoutRevokesBearer(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	login := pivLoginSession(t, cluster)
	bearer := login.AccessToken

	requireBearerValid(t, cluster, bearer)
	status, _, body := sessionGuardRequest(t, cluster, http.MethodGet, sessionGuardProtectedPath, bearer)
	require.Equal(t, http.StatusOK, status,
		"the minted bearer was refused at %s before logout: %s", sessionGuardProtectedPath, body)

	status, _, body = sessionGuardRequest(t, cluster, http.MethodPost, sessionGuardLogoutPath, bearer)
	require.Equal(t, http.StatusOK, status, "logout failed: %s", body)

	for _, probe := range []struct {
		method string
		path   string
	}{
		{method: http.MethodPost, path: sessionGuardValidatePath},
		{method: http.MethodGet, path: sessionGuardProtectedPath},
	} {
		var lastStatus int
		var lastBody string
		refused := assert.Eventually(t, func() bool {
			lastStatus, _, lastBody = sessionGuardRequest(t, cluster, probe.method, probe.path, bearer)
			return lastStatus == http.StatusUnauthorized
		}, sessionGuardRevocationWait, time.Second)
		assert.True(t, refused,
			"%s %s still answers the logged-out bearer %d after %s, want 401: %s",
			probe.method, probe.path, lastStatus, sessionGuardRevocationWait, lastBody)
	}
}

// TestSessionGuard_UIBundleIsPublicAndStatic proves the SPA the guard runs in
// is served to a caller holding no bearer, as a static page, while a data
// route on the same listener still refuses that caller.
func TestSessionGuard_UIBundleIsPublicAndStatic(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	status, header, body := sessionGuardRequest(t, cluster, http.MethodGet, "/ui/", "")
	require.Equal(t, http.StatusOK, status, "GET /ui/ with no bearer: %s", body)
	assert.True(t, strings.HasPrefix(header.Get("Content-Type"), "text/html"),
		"GET /ui/ Content-Type = %q, want text/html", header.Get("Content-Type"))
	assert.Equal(t, "no-cache", header.Get("Cache-Control"),
		"GET /ui/ must revalidate the entry page on every load")
	assert.Contains(t, strings.ToLower(body), "<html", "GET /ui/ did not serve the bundle's entry page")

	status, _, body = sessionGuardRequest(t, cluster, http.MethodGet, sessionGuardProtectedPath, "")
	assert.Equal(t, http.StatusUnauthorized, status,
		"GET %s with no bearer: want 401 beside the public bundle, body: %s", sessionGuardProtectedPath, body)
}
