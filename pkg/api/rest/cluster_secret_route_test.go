//go:build rest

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
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// The cluster-secret route, once bound, serves the handler set now: a
// handler replaced after the bind (UpdateCA's new CA) serves the next request
// on the same bound route, and a replacement racing requests is synchronized.
func TestClusterSecretRoute_BoundRouteServesTheCurrentHandler(t *testing.T) {
	var spec *RouteSpec
	for _, rs := range rawRouteSpecs() {
		if rs.Method == http.MethodPost && rs.Pattern == "/api/v1/cluster/secret" {
			spec = &rs
			break
		}
	}
	if spec == nil {
		t.Fatal("no cluster-secret route spec")
	}

	served := func(tag string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(tag)) }
	}
	s := &Server{}
	if spec.Enabled(s) {
		t.Fatal("the route is enabled with no handler set")
	}
	s.SetClusterSecretHandler(served("before"))
	if !spec.Enabled(s) {
		t.Fatal("the route is not enabled with a handler set")
	}
	bound := spec.Handler(s)

	call := func() string {
		rec := httptest.NewRecorder()
		bound(rec, httptest.NewRequest(http.MethodPost, "/api/v1/cluster/secret", nil))
		return rec.Body.String()
	}
	if got := call(); got != "before" {
		t.Fatalf("before rotation the bound route served %q", got)
	}

	s.SetClusterSecretHandler(served("after"))
	if got := call(); got != "after" {
		t.Fatalf("after rotation the same bound route served %q, want the current handler", got)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 100 {
			s.SetClusterSecretHandler(served("after"))
		}
	}()
	go func() {
		defer wg.Done()
		for range 100 {
			_ = call()
		}
	}()
	wg.Wait()
}
