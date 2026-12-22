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

package transport

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// TestCredentialRedirectPolicy is the one table of the shared redirect rule:
// same host, other host, https to http, and each credential header.
func TestCredentialRedirectPolicy(t *testing.T) {
	type tc struct {
		name   string
		first  string
		header string // credential header set on the first hop; "" for none
		value  string
		next   string
		refuse bool
	}
	cases := []tc{
		{name: "same host https", first: "https://api.example/a", header: "Authorization", value: "Bearer t", next: "https://api.example/b"},
		{name: "same host explicit default port", first: "https://api.example/a", header: "Authorization", value: "Bearer t", next: "https://api.example:443/b", refuse: true},
		{name: "other host", first: "https://api.example/a", header: "Authorization", value: "Bearer t", next: "https://evil.example/b", refuse: true},
		{name: "other port", first: "https://api.example:8443/a", header: "Authorization", value: "Bearer t", next: "https://api.example:9443/b", refuse: true},
		{name: "host case differs", first: "https://api.example/a", header: "Authorization", value: "Bearer t", next: "https://API.example/b", refuse: true},
		{name: "https to http same host", first: "https://api.example/a", header: "Authorization", value: "Bearer t", next: "http://api.example/b", refuse: true},
		{name: "http to https same host", first: "http://api.example/a", header: "Authorization", value: "Bearer t", next: "https://api.example/b", refuse: true},
		{name: "empty credential value still counts", first: "https://api.example/a", header: "Authorization", value: "", next: "https://evil.example/b", refuse: true},
		{name: "no credential other host", first: "https://api.example/a", next: "https://evil.example/b"},
		{name: "no credential https to http", first: "https://api.example/a", next: "http://api.example/b"},
	}
	for _, h := range credentialHeaders {
		for _, name := range []string{h, strings.ToLower(h)} {
			cases = append(cases,
				tc{name: name + " same host", first: "https://api.example/a", header: name, value: "v", next: "https://api.example/b"},
				tc{name: name + " other host", first: "https://api.example/a", header: name, value: "v", next: "https://evil.example/b", refuse: true},
				tc{name: name + " https to http", first: "https://api.example/a", header: name, value: "v", next: "http://api.example/b", refuse: true},
			)
		}
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			first, err := http.NewRequest(http.MethodGet, c.first, nil)
			if err != nil {
				t.Fatal(err)
			}
			if c.header != "" {
				first.Header.Set(c.header, c.value)
			}
			next, err := http.NewRequest(http.MethodGet, c.next, nil)
			if err != nil {
				t.Fatal(err)
			}
			var prevCalls int
			prev := func(*http.Request, []*http.Request) error { prevCalls++; return nil }
			err = CredentialRedirectPolicy(prev)(next, []*http.Request{first})
			if c.refuse {
				if !errors.Is(err, ErrInsecureRedirect) {
					t.Fatalf("err = %v, want ErrInsecureRedirect", err)
				}
				if prevCalls != 0 {
					t.Fatalf("prev ran %d times on a refused redirect, want 0", prevCalls)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if prevCalls != 1 {
				t.Fatalf("prev ran %d times, want 1", prevCalls)
			}
		})
	}
}

func TestCredentialRedirectPolicy_PrevErrorAndDefaultLimit(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://h/", nil)
	stop := errors.New("caller stop")
	if err := CredentialRedirectPolicy(func(*http.Request, []*http.Request) error { return stop })(req, []*http.Request{req}); !errors.Is(err, stop) {
		t.Fatalf("err = %v, want the caller's error", err)
	}
	via := make([]*http.Request, MaxRedirects)
	for i := range via {
		via[i] = req
	}
	policy := CredentialRedirectPolicy(nil)
	if err := policy(req, via); err == nil {
		t.Fatalf("want an error after %d redirects", MaxRedirects)
	}
	if err := policy(req, via[:1]); err != nil {
		t.Fatalf("one redirect: %v", err)
	}
}

func TestCredentialRedirectPolicy_ErrorRedactsPassword(t *testing.T) {
	first, _ := http.NewRequest(http.MethodGet, "https://api.example/", nil)
	first.Header.Set("Cookie", "s=1")
	next, _ := http.NewRequest(http.MethodGet, "http://user:hunter2@api.example/", nil)
	err := CredentialRedirectPolicy(nil)(next, []*http.Request{first})
	if !errors.Is(err, ErrInsecureRedirect) {
		t.Fatalf("err = %v, want ErrInsecureRedirect", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error leaks the URL password: %v", err)
	}
}

func TestHasCredentialHeader(t *testing.T) {
	for _, name := range credentialHeaders {
		h := http.Header{}
		h.Set(name, "v")
		if !HasCredentialHeader(h) {
			t.Errorf("HasCredentialHeader(%s) = false, want true", name)
		}
	}
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	if HasCredentialHeader(h) {
		t.Error("HasCredentialHeader(no credentials) = true, want false")
	}
}
