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

package stdmethod

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"
)

// TestHandle_StandardMethodsOnly proves a method registered with chi is not
// served, and every standard one is.
func TestHandle_StandardMethodsOnly(t *testing.T) {
	const extra = "STDMETHODTEST"
	chi.RegisterMethod(extra)
	router := chi.NewRouter()
	Handle(router, "/x", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	serve := func(method string) int {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, "/x", nil))
		return rec.Code
	}
	for _, method := range methods {
		require.Equal(t, http.StatusTeapot, serve(method), method)
	}
	require.Equal(t, http.StatusMethodNotAllowed, serve(extra))
}
