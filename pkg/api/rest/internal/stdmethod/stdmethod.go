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

// Package stdmethod mounts a handler on a chi route for the standard HTTP
// methods only. chi's own Handle also serves QUERY and every method registered
// with chi.RegisterMethod, so a route mounted with it would start to answer
// QUERY, and LOCK and UNLOCK, which only the state backend's routes use.
package stdmethod

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// methods are the methods chi serves without chi.RegisterMethod, but QUERY.
var methods = [...]string{
	http.MethodConnect,
	http.MethodDelete,
	http.MethodGet,
	http.MethodHead,
	http.MethodOptions,
	http.MethodPatch,
	http.MethodPost,
	http.MethodPut,
	http.MethodTrace,
}

// Handle serves h at pattern on r for every standard method.
func Handle(r chi.Router, pattern string, h http.Handler) {
	for _, method := range methods {
		r.Method(method, pattern, h)
	}
}
