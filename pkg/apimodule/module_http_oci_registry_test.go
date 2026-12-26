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

package apimodule

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
)

// ociStubStatus is a status the REST server cannot produce itself, so a
// response with it came from the stub registry handler.
const ociStubStatus = 299

// ociPathStub records the method and path of the last request it served.
type ociPathStub struct{ last string }

func (s *ociPathStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.last = r.Method + " " + r.URL.Path
	w.WriteHeader(ociStubStatus)
}

// TestModuleRegisterHTTP_ServesOCIRegistryPublicly proves the node's unified
// HTTP surface carries the OCI distribution routes as public registrations
// (the registry authenticates them itself), answers 503 UNAVAILABLE until a
// registry handler is set on the REST server, and then forwards the full
// /v2 path to it without a platform token.
func TestModuleRegisterHTTP_ServesOCIRegistryPublicly(t *testing.T) {
	srv := newModuleRESTServer(t)
	m := newHTTPModule(t, func() *restapi.Server { return srv })

	reg, recs := newCaptureRegistrar()
	m.RegisterHTTP(reg)

	got := map[string]captured{}
	for _, rec := range *recs {
		got[rec.method+" "+rec.pattern] = rec
	}
	route := func(key string) http.HandlerFunc {
		t.Helper()
		rec, ok := got[key]
		require.True(t, ok, "%s must be registered on the module surface", key)
		require.True(t, rec.public, "%s must register public", key)
		return rec.handler
	}
	for _, key := range []string{
		"GET /v2", "HEAD /v2",
		"GET /v2/*", "HEAD /v2/*", "POST /v2/*", "PUT /v2/*", "PATCH /v2/*", "DELETE /v2/*",
	} {
		route(key)
	}

	serve := func(key, method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		require.Empty(t, req.Header.Get("Authorization"))
		route(key)(w, req)
		return w
	}

	// No registry handler composed: 503 with the OCI UNAVAILABLE body.
	w := serve("GET /v2/*", http.MethodGet, "/v2/")
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	var body struct {
		Errors []struct {
			Code string `json:"code"`
		} `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Len(t, body.Errors, 1)
	require.Equal(t, "UNAVAILABLE", body.Errors[0].Code)

	stub := &ociPathStub{}
	srv.SetOCIRegistryHandler(stub)

	w = serve("GET /v2/*", http.MethodGet, "/v2/")
	require.Equal(t, ociStubStatus, w.Code, w.Body.String())
	require.Equal(t, "GET /v2/", stub.last)

	w = serve("PUT /v2/*", http.MethodPut, "/v2/r/blobs/uploads/x")
	require.Equal(t, ociStubStatus, w.Code, w.Body.String())
	require.Equal(t, "PUT /v2/r/blobs/uploads/x", stub.last)
}
