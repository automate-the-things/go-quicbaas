//go:build quic && rest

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

package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// testQUICOrigin is the origin newQUICTestRequest's URL belongs to.
var testQUICOrigin = &url.URL{Scheme: "https", Host: "example.invalid"}

// recordingRoundTripper is a stub base transport that records the request
// it was handed and answers 200 without touching the network.
type recordingRoundTripper struct {
	got    *http.Request
	closed bool
}

func (r *recordingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	r.got = req
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: req}, nil
}

func (r *recordingRoundTripper) CloseIdleConnections() { r.closed = true }

func newQUICTestRequest(t *testing.T) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "https://example.invalid/api/v1/secrets", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	return req
}

func TestQUICBearerRoundTripperSetsStoredToken(t *testing.T) {
	base := &recordingRoundTripper{}
	rt := &bearerRoundTripper{base: base, token: "tok-123", origin: testQUICOrigin}
	req := newQUICTestRequest(t)

	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	_ = resp.Body.Close()

	if base.got == nil {
		t.Fatal("base transport was not called")
	}
	if got := base.got.Header.Get("Authorization"); got != "Bearer tok-123" {
		t.Fatalf("Authorization = %q, want %q", got, "Bearer tok-123")
	}
	if got := req.Header.Get("Authorization"); got != "" {
		t.Fatalf("caller's request was mutated: Authorization = %q", got)
	}
	if base.got == req {
		t.Fatal("base transport got the caller's request, want a clone")
	}
}

func TestQUICBearerRoundTripperEmptyTokenSendsNoHeader(t *testing.T) {
	base := &recordingRoundTripper{}
	rt := &bearerRoundTripper{base: base, token: "", origin: testQUICOrigin}
	req := newQUICTestRequest(t)

	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	_ = resp.Body.Close()

	if _, ok := base.got.Header["Authorization"]; ok {
		t.Fatalf("Authorization header set with an empty token: %q", base.got.Header.Get("Authorization"))
	}
}

func TestQUICBearerRoundTripperKeepsExistingAuthorization(t *testing.T) {
	base := &recordingRoundTripper{}
	rt := &bearerRoundTripper{base: base, token: "tok-123", origin: testQUICOrigin}
	req := newQUICTestRequest(t)
	req.Header.Set("Authorization", "Bearer caller-token")

	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	_ = resp.Body.Close()

	if got := base.got.Header.Get("Authorization"); got != "Bearer caller-token" {
		t.Fatalf("Authorization = %q, want the caller's %q", got, "Bearer caller-token")
	}
}

func TestQUICBearerRoundTripperForwardsCloseIdleConnections(t *testing.T) {
	base := &recordingRoundTripper{}
	client := &http.Client{Transport: &bearerRoundTripper{base: base, token: "tok-123", origin: testQUICOrigin}}

	client.CloseIdleConnections()

	if !base.closed {
		t.Fatal("CloseIdleConnections did not reach the base transport")
	}
}

func TestQUICBearerRoundTripperOmitsTokenForOtherOrigin(t *testing.T) {
	base := &recordingRoundTripper{}
	rt := &bearerRoundTripper{base: base, token: "tok-123", origin: testQUICOrigin}
	for _, target := range []string{
		"https://attacker.invalid/api/v1/secrets",
		"http://example.invalid/api/v1/secrets",
		"https://example.invalid:8443/api/v1/secrets",
	} {
		req, err := http.NewRequest(http.MethodGet, target, nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		resp, err := rt.RoundTrip(req)
		if err != nil {
			t.Fatalf("round trip %s: %v", target, err)
		}
		_ = resp.Body.Close()
		if got := base.got.Header.Get("Authorization"); got != "" {
			t.Fatalf("%s got Authorization %q, want none", target, got)
		}
	}
}

func TestQUICBearerRoundTripperNilOriginSendsNoToken(t *testing.T) {
	base := &recordingRoundTripper{}
	rt := &bearerRoundTripper{base: base, token: "tok-123"}
	resp, err := rt.RoundTrip(newQUICTestRequest(t))
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	_ = resp.Body.Close()
	if got := base.got.Header.Get("Authorization"); got != "" {
		t.Fatalf("Authorization = %q, want none without an origin", got)
	}
}

// TestQUICClientRefusesCrossOriginRedirect runs two origins: the configured
// one redirects to the other, which must never be reached nor see the token.
func TestQUICClientRefusesCrossOriginRedirect(t *testing.T) {
	var otherHits atomic.Int32
	var otherAuth atomic.Value
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHits.Add(1)
		otherAuth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()
	var homeAuth atomic.Value
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		homeAuth.Store(r.Header.Get("Authorization"))
		if r.URL.Path == "/same" {
			http.Redirect(w, r, "/landed", http.StatusFound)
			return
		}
		if r.URL.Path == "/landed" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, other.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer home.Close()

	origin, err := url.Parse(home.URL)
	if err != nil {
		t.Fatalf("parse origin: %v", err)
	}
	client := &http.Client{
		Transport:     &bearerRoundTripper{base: http.DefaultTransport, token: "tok-123", origin: origin},
		CheckRedirect: sameOriginRedirect(origin),
	}

	resp, err := client.Post(home.URL+"/api/v1/secrets", "application/json", strings.NewReader(`{"value":"s3cret"}`))
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("cross-origin redirect was followed, want an error")
	}
	if !strings.Contains(err.Error(), "cross-origin redirect") {
		t.Fatalf("error = %v, want a cross-origin redirect refusal", err)
	}
	if n := otherHits.Load(); n != 0 {
		t.Fatalf("other origin was reached %d times, want 0", n)
	}
	if got := homeAuth.Load(); got != "Bearer tok-123" {
		t.Fatalf("home origin Authorization = %v, want the bearer", got)
	}

	// A same-origin redirect is still followed and keeps the bearer.
	homeAuth.Store("")
	resp, err = client.Get(home.URL + "/same")
	if err != nil {
		t.Fatalf("same-origin redirect: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Path != "/landed" {
		t.Fatalf("same-origin redirect ended at %s with %d", resp.Request.URL.Path, resp.StatusCode)
	}
	if got := homeAuth.Load(); got != "Bearer tok-123" {
		t.Fatalf("same-origin redirect Authorization = %v, want the bearer", got)
	}
}
