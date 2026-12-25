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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// GET /api/v1/xkms/ca/node-link-trust serves the member CAs read at the
// request under ca:read, answers 503 naming the missing members while the
// set is incomplete, and 503 while no source is installed.
func TestNodeLinkTrustRoute_ServesTheCurrentSetOrRefuses(t *testing.T) {
	var spec *RouteSpec
	for _, rs := range rawRouteSpecs() {
		if rs.Method == http.MethodGet && rs.Pattern == "/api/v1/xkms/ca/node-link-trust" {
			spec = &rs
			break
		}
	}
	if spec == nil {
		t.Fatal("no node-link-trust route spec")
	}
	if got := frozenRoutePermissions["GET /api/v1/xkms/ca/node-link-trust"]; got.auth != RouteAuthPermission || got.resource != "ca" || got.action != "read" {
		t.Fatalf("node-link-trust permission = %+v, want ca:read", got)
	}

	s := &Server{}
	bound := spec.Handler(s)
	call := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		bound(rec, httptest.NewRequest(http.MethodGet, "/api/v1/xkms/ca/node-link-trust", nil))
		return rec
	}

	if rec := call(); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("with no source the route answered %d, want 503", rec.Code)
	}

	s.SetNodeLinkTrustSource(func(context.Context) ([]byte, error) {
		return nil, errors.New("node-link trust is incomplete: no published CA for cluster members node-3")
	})
	if rec := call(); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "node-3") {
		t.Fatalf("with an incomplete set the route answered %d %q, want 503 naming node-3", rec.Code, rec.Body.String())
	}

	bundle := []byte("platform CA\nmember 2 CA\n")
	s.SetNodeLinkTrustSource(func(context.Context) ([]byte, error) { return bundle, nil })
	rec := call()
	var out NodeLinkTrustResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || !bytes.Equal(out.BundlePEM, bundle) {
		t.Fatalf("with a complete set the route answered %d %q, want 200 with the bundle", rec.Code, rec.Body.String())
	}
}
