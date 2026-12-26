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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// TestSecurityOfficerGate_HTTPRoutes proves every route reserved for the
// Security Officer refuses the system Owner before its handler runs, and lets
// the Security Officer through to it. The REST server never composes here, so
// a request that reaches the handler gets its "still composing" answer.
func TestSecurityOfficerGate_HTTPRoutes(t *testing.T) {
	m := newHTTPModule(t, func() *restapi.Server { return nil })
	registrar, recs := newCaptureRegistrar()
	m.RegisterHTTP(registrar)

	send := func(rec captured, roleName string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(rec.method, "/", http.NoBody)
		req = req.WithContext(qrdbsdk.WithIdentity(req.Context(), systemRoleIdentity(qrdbsdk.SystemTenantID, roleName)))
		w := httptest.NewRecorder()
		rec.handler(w, req)
		return w
	}

	reserved := map[string]bool{}
	for _, rec := range *recs {
		if rec.public || !permission.SecurityOfficerOnly(rec.perm) {
			continue
		}
		route := rec.method + " " + rec.pattern
		reserved[route] = true
		assert.Equal(t, http.StatusForbidden, send(rec, qrdbsdk.RoleNameOwner).Code, route)

		admitted := send(rec, qrdbsdk.RoleNameSO)
		assert.Equal(t, http.StatusServiceUnavailable, admitted.Code, route)
		assert.Contains(t, admitted.Body.String(), "still composing", route)
	}
	for _, route := range []string{
		"POST /api/v1/cache/clear",
		"PUT /api/v1/cache/config",
		"DELETE /api/v1/embedding/cache",
		"PUT /api/v1/embedding/providers/default",
		"PUT /api/v1/embedding/providers/{name}/status",
	} {
		assert.True(t, reserved[route], "%s is not reserved", route)
	}
}
