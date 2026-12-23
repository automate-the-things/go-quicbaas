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

package bodysecret

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

type otherKey struct{}

func TestMarked(t *testing.T) {
	base := context.Background()
	if Marked(base) {
		t.Fatal("background context is marked")
	}
	if Marked(context.WithValue(base, otherKey{}, true)) {
		t.Fatal("another key's value counts as the mark")
	}
	marked := With(base)
	if !Marked(marked) {
		t.Fatal("With did not mark the context")
	}
	if Marked(base) {
		t.Fatal("With changed its parent")
	}
	child, cancel := context.WithCancel(marked)
	defer cancel()
	if !Marked(child) {
		t.Fatal("a derived context lost the mark")
	}
}

// TestMarked_RedirectHopKeepsMark pins the property the package doc relies
// on: net/http gives a redirect hop the first request's context.
func TestMarked_RedirectHopKeepsMark(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a" {
			http.Redirect(w, r, "/b", http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	var hops, markedHops int
	client := &http.Client{CheckRedirect: func(req *http.Request, _ []*http.Request) error {
		hops++
		if Marked(req.Context()) {
			markedHops++
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(With(context.Background()), http.MethodGet, srv.URL+"/a", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if hops != 1 || markedHops != 1 {
		t.Fatalf("hops = %d, marked hops = %d; want 1 and 1", hops, markedHops)
	}
}
