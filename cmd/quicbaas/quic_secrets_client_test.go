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
	"testing"
)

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
	rt := &bearerRoundTripper{base: base, token: "tok-123"}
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
	rt := &bearerRoundTripper{base: base, token: ""}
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
	rt := &bearerRoundTripper{base: base, token: "tok-123"}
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
	client := &http.Client{Transport: &bearerRoundTripper{base: base, token: "tok-123"}}

	client.CloseIdleConnections()

	if !base.closed {
		t.Fatal("CloseIdleConnections did not reach the base transport")
	}
}
