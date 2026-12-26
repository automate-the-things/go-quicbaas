//go:build integration && rest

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

// SPEC row fleet-node-enrolment (go-quicbaas#3550), slice fleet-node-object:
// a tenant declares a fleet node over the REST handlers, on the tenant-routed
// store. Run by `make integration-test-fleet-node-enrolment`.

package fleet_enrollment_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// FleetNodeDeclarations serves the fixture's declarations, as the facade does.
func (s *enrollmentService) FleetNodeDeclarations() service.FleetNodeDeclarationService {
	return s.nodeDeclarations
}

func TestE2E_FleetNodeEnrolment_Declaration(t *testing.T) {
	f := newEnrollmentFixture(t)
	require.NoError(t, f.nodeDeclarations.(service.FleetNodeDeclarationBinder).BindFleetNodeDeclarations(f.store))
	const base = "/api/v1/fleet/declared-nodes"
	router := chi.NewRouter()
	router.Post(base, f.server.HandleDeclareFleetNode)
	router.Get(base, f.server.HandleListFleetNodeDeclarations)
	router.Get(base+"/{id}", f.server.HandleGetFleetNodeDeclaration)
	router.Delete(base+"/{id}", f.server.HandleDeleteFleetNodeDeclaration)
	call := func(tenant, method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, base+target, strings.NewReader(body))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req.WithContext(tenantctx.WithTenant(req.Context(), tenant)))
		return w
	}
	id := func(tenant string) string {
		d, err := f.nodeDeclarations.GetFleetNodeDeclarationByName(tenantctx.WithTenant(t.Context(), tenant), "", "node-a")
		require.NoError(t, err)
		return d.ID
	}

	const body = `{"name":"node-a","dns_names":["a.example.com"]}`
	require.Equal(t, http.StatusCreated, call("acme", http.MethodPost, "", body).Code)
	first := id("acme")
	require.Equal(t, http.StatusConflict, call("acme", http.MethodPost, "", `{"name":"node-b","dns_names":["a.example.com"]}`).Code)
	require.Equal(t, http.StatusCreated, call("other", http.MethodPost, "", body).Code, "names are reserved per tenant")

	require.Equal(t, http.StatusNotFound, call("other", http.MethodGet, "/"+first, "").Code)
	require.Equal(t, http.StatusNotFound, call("other", http.MethodDelete, "/"+first, "").Code)
	w := call("acme", http.MethodGet, "", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), first)
	require.NotContains(t, w.Body.String(), id("other"))
	for _, tenant := range []string{"acme", "other"} {
		keys, err := f.store.List(tenantctx.WithTenant(t.Context(), tenant), "")
		require.NoError(t, err)
		require.Equal(t, []string{"orch/fleet-node-declarations/" + tenant}, keys, "a tenant's register is in its own namespace")
	}

	require.Equal(t, http.StatusNoContent, call("acme", http.MethodDelete, "/"+first, "").Code)
	require.Equal(t, http.StatusCreated, call("acme", http.MethodPost, "", body).Code, "a delete releases the names")
	require.NotEqual(t, first, id("acme"), "an id is never reused")
	require.Equal(t, http.StatusNotFound, call("acme", http.MethodGet, "/"+first, "").Code)
}
