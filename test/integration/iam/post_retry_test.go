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

//go:build integration
// +build integration

package iam_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// A tenant create's 409 may be the caller's own create only when an earlier
// attempt reached the server and got no response. postJSON runs against a
// stub server, so this test needs no cluster.
func TestPostJSONTenantConflictNeedsSentRequest(t *testing.T) {
	body := map[string]interface{}{"id": "burnin", "name": "Burn-in"}

	type stub struct {
		posts      atomic.Int32
		tenantGets atomic.Int32
	}
	newServer := func(s *stub, answerPost func(n int32, w http.ResponseWriter)) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tenants":
				answerPost(s.posts.Add(1), w)
			case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tenants/burnin":
				s.tenantGets.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"burnin","name":"Burn-in"}`))
			case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/tenants/burnin/roles/"):
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{}`))
			default:
				http.NotFound(w, r)
			}
		}))
	}
	conflict := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"tenant already exists"}`))
	}

	t.Run("login failed, then 409", func(t *testing.T) {
		s := &stub{}
		srv := newServer(s, func(_ int32, w http.ResponseWriter) { conflict(w) })
		defer srv.Close()

		var logins atomic.Int32
		tc := &testCluster{httpEndpoint: srv.URL, client: srv.Client()}
		tc.bearer = func(context.Context) (string, error) {
			if logins.Add(1) == 1 {
				return "", errors.New("login refused")
			}
			return "tok", nil
		}

		err := tc.postJSON("/api/v1/tenants", body, nil)
		if err == nil {
			t.Errorf("a 409 after an attempt that was never sent was taken as the caller's own create")
		}
		if n := s.posts.Load(); n != 1 {
			t.Errorf("POST count = %d, want 1", n)
		}
		if n := s.tenantGets.Load(); n != 0 {
			t.Errorf("tenant GET count = %d, want 0: the 409 was checked as a possibly completed create", n)
		}
	})

	t.Run("sent, no response, then 409", func(t *testing.T) {
		s := &stub{}
		srv := newServer(s, func(n int32, w http.ResponseWriter) {
			if n == 1 {
				hj, ok := w.(http.Hijacker)
				if !ok {
					t.Errorf("response writer cannot be hijacked")
					return
				}
				conn, _, err := hj.Hijack()
				if err != nil {
					t.Errorf("hijack: %v", err)
					return
				}
				_ = conn.Close()
				return
			}
			conflict(w)
		})
		defer srv.Close()

		tc := &testCluster{httpEndpoint: srv.URL, client: srv.Client()}
		var got map[string]interface{}
		if err := tc.postJSON("/api/v1/tenants", body, &got); err != nil {
			t.Fatalf("postJSON after a sent attempt with no response: %v", err)
		}
		if got["id"] != "burnin" {
			t.Errorf("target id = %v, want burnin", got["id"])
		}
		if n := s.posts.Load(); n != 2 {
			t.Errorf("POST count = %d, want 2", n)
		}
	})
}
