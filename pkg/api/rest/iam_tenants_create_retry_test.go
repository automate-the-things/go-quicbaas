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
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// retiringEngine retires a tenant ID for good when its tenant is deleted, as
// the qrdb engine does.
type retiringEngine struct {
	live, retired map[string]bool
	names         map[string]string
}

func (e *retiringEngine) EngineTenant(_ context.Context, id string) (string, bool, error) {
	return e.names[id], e.live[id], nil
}

func (e *retiringEngine) RenameEngineTenant(_ context.Context, id, name string) error {
	if !e.live[id] {
		return qrdbsdk.ErrTenantMissing
	}
	e.names[id] = name
	return nil
}

func (e *retiringEngine) CreateTenant(_ context.Context, id, name, _ string) error {
	switch {
	case e.retired[id]:
		return &qrdbsdk.TenantDeletedError{}
	case e.live[id]:
		return qrdbsdk.ErrTenantExists
	}
	if e.names == nil {
		e.names = map[string]string{}
	}
	e.live[id] = true
	e.names[id] = name
	return nil
}

func (e *retiringEngine) DeleteTenant(_ context.Context, id string) error {
	delete(e.live, id)
	e.retired[id] = true
	return nil
}

func (e *retiringEngine) UpdateQuotas(context.Context, string, qrdbsdk.Quotas) error { return nil }

func (e *retiringEngine) UpdateEntitlements(context.Context, string, qrdbsdk.Entitlements) error {
	return nil
}

// electionSeeder cannot write a role while an election is held.
type electionSeeder struct {
	held  bool
	calls int
}

func (s *electionSeeder) SeedBuiltInRoles(context.Context, string) error {
	s.calls++
	if s.held {
		return tenantSeedChain(&qrdbservice.NotLeaderError{ShardID: 1})
	}
	return nil
}

func (s *electionSeeder) DeleteBuiltInRoles(context.Context, string) error { return nil }

func getTenant(handler *IAMHandler, tenantID string) *httptest.ResponseRecorder {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tenant_id", tenantID)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/"+tenantID, nil)
	w := httptest.NewRecorder()
	handler.GetTenant(w, req.WithContext(context.WithValue(tenantctx.WithTenant(req.Context(), tenantID), chi.RouteCtxKey, rctx)))
	return w
}

// TestCreateTenant_RetrySameIDAfterElection holds an election past the seed
// retry window (about three seconds) while a tenant is created. The answer is
// the retryable 503, and the same request succeeds once the election ends. An
// ID that a real delete retired stays refused.
func TestCreateTenant_RetrySameIDAfterElection(t *testing.T) {
	handler, tenants := newRealTenantManagerHandler(t)
	seeder := &electionSeeder{held: true}
	tenants.SetQRDBTenantProvisioner(&retiringEngine{live: map[string]bool{}, retired: map[string]bool{}})
	tenants.SetRoleSeeder(seeder)
	post := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", strings.NewReader(`{"id":"burnin","name":"Burn-in"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.CreateTenant(w, req)
		return w
	}

	w := post()
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	require.Greater(t, seeder.calls, 1, "the election must outlast the seed retries")

	// Until then the tenant is refused, and the list shows its state only.
	w = getTenant(handler, "burnin")
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	w = putTenant(handler, "burnin", `{"name":"Other"}`)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	w = httptest.NewRecorder()
	handler.ListTenants(w, httptest.NewRequest(http.MethodGet, "/api/v1/tenants", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"provisioning":{"state":"unfinished"}`)
	require.NotContains(t, w.Body.String(), `"attempt"`)
	require.NotContains(t, w.Body.String(), `"request"`)

	seeder.held = false
	w = post()
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "provisioning")

	w = post()
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())

	require.NoError(t, tenants.DeleteTenant(context.Background(), "burnin"))
	w = post()
	require.Equal(t, http.StatusConflict, w.Code, "a deleted ID stays retired: %s", w.Body.String())
}
