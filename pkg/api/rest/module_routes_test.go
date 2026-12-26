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

package rest

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestModuleRoute_AnswersTheInjectedHandlerOr503: a route bound before its
// module injects the handler answers 503, not 404, and serves the handler from
// the moment it is set, without disturbing one set earlier.
func TestModuleRoute_AnswersTheInjectedHandlerOr503(t *testing.T) {
	server, _, cleanup := setupMockServer(t)
	t.Cleanup(cleanup)
	answer := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }
	}
	first := moduleRoute(http.MethodGet, "/api/v1/first").Handler(server)
	second := moduleRoute(http.MethodGet, "/api/v1/second").Handler(server)
	call := func(h http.HandlerFunc) int {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		return rec.Code
	}

	assert.Equal(t, http.StatusServiceUnavailable, call(first))

	server.SetModuleHandlers(map[ModuleRoute]http.HandlerFunc{
		{Method: http.MethodGet, Pattern: "/api/v1/first"}: answer(http.StatusTeapot),
	})
	assert.Equal(t, http.StatusTeapot, call(first))
	assert.Equal(t, http.StatusServiceUnavailable, call(second))

	server.SetModuleHandlers(map[ModuleRoute]http.HandlerFunc{
		{Method: http.MethodGet, Pattern: "/api/v1/second"}: answer(http.StatusAccepted),
	})
	assert.Equal(t, http.StatusTeapot, call(first))
	assert.Equal(t, http.StatusAccepted, call(second))
}
