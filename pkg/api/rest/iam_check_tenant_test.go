//go:build rest

// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// recordingPEPAuthorizer allows every decision and records each subject it
// is asked about, so a test can tell whether a check reached the engine and
// in which tenant.
type recordingPEPAuthorizer struct{ subjects []iam.Subject }

func (a *recordingPEPAuthorizer) Authorize(_ context.Context, subject *iam.Subject, _, _ string) error {
	a.subjects = append(a.subjects, *subject)
	return nil
}

func newRecordingPEPHandler(t *testing.T) (*IAMHandler, *recordingPEPAuthorizer) {
	t.Helper()
	authz := &recordingPEPAuthorizer{}
	handler, cleanup := setupPolicyHandlerWithEngine(t, iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage:        iam.NewMemoryStorage(),
		RBACAuthorizer: authz,
	}))
	t.Cleanup(cleanup)
	return handler, authz
}

// pepHandler sends one subject to CheckAccess or BatchCheckAccess and
// returns the recorder and the allowed flag of every result. The batch puts
// a check of the caller's own tenant first.
type pepHandler struct {
	name string
	send func(t *testing.T, h *IAMHandler, ctx context.Context, subject iam.Subject) (*httptest.ResponseRecorder, []bool)
}

func pepRequest(t *testing.T, ctx context.Context, target string, body interface{}) *http.Request {
	t.Helper()
	req := policyRequest(t, http.MethodPost, target, body, nil)
	if ctx != nil {
		req = req.WithContext(ctx)
	}
	return req
}

var pepHandlers = []pepHandler{
	{name: "CheckAccess", send: func(t *testing.T, h *IAMHandler, ctx context.Context, subject iam.Subject) (*httptest.ResponseRecorder, []bool) {
		w := httptest.NewRecorder()
		h.CheckAccess(w, pepRequest(t, ctx, "/api/v1/pep/check",
			iam.CheckRequest{Subject: subject, Action: "read", Resource: "docs"}))
		if w.Code != http.StatusOK {
			return w, nil
		}
		var resp iam.CheckResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		return w, []bool{resp.Allowed}
	}},
	{name: "BatchCheckAccess", send: func(t *testing.T, h *IAMHandler, ctx context.Context, subject iam.Subject) (*httptest.ResponseRecorder, []bool) {
		w := httptest.NewRecorder()
		own := iam.Subject{ID: "u0", Authenticated: true}
		h.BatchCheckAccess(w, pepRequest(t, ctx, "/api/v1/pep/batch-check", map[string]interface{}{
			"checks": []iam.CheckRequest{
				{Subject: own, Action: "read", Resource: "docs"},
				{Subject: subject, Action: "read", Resource: "docs"},
			},
		}))
		if w.Code != http.StatusOK {
			return w, nil
		}
		var resp struct {
			Results []iam.CheckResponse `json:"results"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		allowed := make([]bool, 0, len(resp.Results))
		for _, res := range resp.Results {
			allowed = append(allowed, res.Allowed)
		}
		return w, allowed
	}},
}

func TestPEPCheck_RefusesAnotherTenant(t *testing.T) {
	acme := tenantctx.WithTenant(context.Background(), "acme")
	tests := []struct {
		name    string
		ctx     context.Context
		subject iam.Subject
	}{
		{name: "tenant_id names another tenant", ctx: acme,
			subject: iam.Subject{ID: "u1", TenantID: "globex"}},
		{name: "the alias alone names another tenant", ctx: acme,
			subject: iam.Subject{ID: "u1", Tenant: "globex"}},
		{name: "the alias names another tenant beside the caller's tenant_id", ctx: acme,
			subject: iam.Subject{ID: "u1", TenantID: "acme", Tenant: "globex"}},
		{name: "another tenant with roles", ctx: acme,
			subject: iam.Subject{ID: "u1", TenantID: "globex", Roles: []string{"admin"}}},
		{name: "the system tenant with roles", ctx: acme,
			subject: iam.Subject{ID: "u1", TenantID: iam.SystemTenantID, Roles: []string{"super_admin"}}},
		{name: "a system caller names a tenant", ctx: tenantctx.WithSystem(context.Background()),
			subject: iam.Subject{ID: "u1", TenantID: "acme"}},
		{name: "no tenant bound", ctx: context.Background(),
			subject: iam.Subject{ID: "u1", TenantID: "acme"}},
	}
	for _, handler := range pepHandlers {
		for _, tc := range tests {
			t.Run(handler.name+"/"+tc.name, func(t *testing.T) {
				h, authz := newRecordingPEPHandler(t)
				tc.subject.Authenticated = true
				w, _ := handler.send(t, h, tc.ctx, tc.subject)
				assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
				assert.Empty(t, authz.subjects, "no check may reach the engine")
			})
		}
	}
}

func TestPEPCheck_AnswersForTheCallersTenant(t *testing.T) {
	acme := tenantctx.WithTenant(context.Background(), "acme")
	tests := []struct {
		name    string
		subject iam.Subject
	}{
		{name: "tenant_id names the caller's tenant", subject: iam.Subject{ID: "u1", TenantID: "acme"}},
		{name: "the alias names the caller's tenant", subject: iam.Subject{ID: "u1", Tenant: "acme"}},
		{name: "no tenant named", subject: iam.Subject{ID: "u1"}},
	}
	for _, handler := range pepHandlers {
		for _, tc := range tests {
			t.Run(handler.name+"/"+tc.name, func(t *testing.T) {
				h, authz := newRecordingPEPHandler(t)
				tc.subject.Authenticated = true
				w, allowed := handler.send(t, h, acme, tc.subject)
				require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
				require.NotEmpty(t, allowed)
				for _, a := range allowed {
					assert.True(t, a)
				}
				require.Len(t, authz.subjects, len(allowed))
				for _, subject := range authz.subjects {
					assert.Equal(t, "acme", subject.TenantID)
				}
			})
		}
	}
}
