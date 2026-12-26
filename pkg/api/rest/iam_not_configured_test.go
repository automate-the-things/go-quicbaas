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
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// iamHandlerFunc is a handler method of IAMHandler, as a method expression.
type iamHandlerFunc func(*IAMHandler, http.ResponseWriter, *http.Request)

// notConfiguredPolicyRequest builds a policy request for tenant t1.
func notConfiguredPolicyRequest(method, body string) *http.Request {
	r := systemRequest(method, "/policies", strings.NewReader(body))
	return withChiParams(r, map[string]string{"tenant_id": "t1", "policy_name": "test-policy"})
}

// newAuditDeleteAdmin returns an AdminManager that grants user 70001 the
// audit_events:delete permission on tenant1.
func newAuditDeleteAdmin(t *testing.T) *iam.AdminManager {
	t.Helper()
	admin := newTestAdminManager(t)
	_, err := admin.CreateAssignment(tenantctx.WithSystem(context.Background()), iam.CreateAdminAssignmentOptions{
		UserID:      70001,
		AdminRole:   iam.AdminRoleTenantAdmin,
		TenantIDs:   []string{"tenant1"},
		Permissions: []iam.AdminPermission{iam.PermAuditDelete},
		GrantedBy:   "super",
	})
	require.NoError(t, err)
	return admin
}

// TestIAMHandlers_ComponentNotConfigured asserts that a policy or audit
// handler answers 503 when the service has no getter for its component, and
// when the getter returns none, as on a server without an IAM provider.
func TestIAMHandlers_ComponentNotConfigured(t *testing.T) {
	const policyDoc = `{"apiVersion":"iam.quicbaas.io/v1","kind":"Policy","metadata":{"name":"test-policy","version":"1"},"spec":{"rules":[{"name":"r1","effect":"allow","actions":["read"],"resources":["*"]}]}}`

	noGetter := func(*testing.T) service.QuicBaaS { return testutil.NewMockQuicBaaS() }
	nilEngine := func(*testing.T) service.QuicBaaS {
		return &mockServiceWithPolicies{QuicBaaS: testutil.NewMockQuicBaaS()}
	}
	nilAdminAndAudit := func(*testing.T) service.QuicBaaS {
		return &adminAuditService{MockQuicBaaS: testutil.NewMockQuicBaaS()}
	}

	type testCase struct {
		name    string
		handle  iamHandlerFunc
		request func() *http.Request
		service func(*testing.T) service.QuicBaaS
		message string
	}
	var cases []testCase

	policies := []struct {
		name   string
		handle iamHandlerFunc
		method string
		body   string
	}{
		{"ListPolicies", (*IAMHandler).ListPolicies, http.MethodGet, ""},
		{"CreatePolicy", (*IAMHandler).CreatePolicy, http.MethodPost, policyDoc},
		{"GetPolicy", (*IAMHandler).GetPolicy, http.MethodGet, ""},
		{"UpdatePolicy", (*IAMHandler).UpdatePolicy, http.MethodPut, policyDoc},
		{"DeletePolicy", (*IAMHandler).DeletePolicy, http.MethodDelete, ""},
		{"ValidatePolicy", (*IAMHandler).ValidatePolicy, http.MethodPost, policyDoc},
		{"TestPolicy", (*IAMHandler).TestPolicy, http.MethodPost,
			`{"policy":` + policyDoc + `,"request":{"subject":{"id":"u1"},"action":"read","resource":"doc"}}`},
		{"CheckAccess", (*IAMHandler).CheckAccess, http.MethodPost,
			`{"subject":{"id":"u1"},"action":"read","resource":"doc"}`},
		{"BatchCheckAccess", (*IAMHandler).BatchCheckAccess, http.MethodPost,
			`{"checks":[{"subject":{"id":"u1"},"action":"read","resource":"doc"}]}`},
		{"SimulatePolicy", (*IAMHandler).SimulatePolicy, http.MethodPost,
			`{"policy":` + policyDoc + `,"check_request":{"subject":{"id":"u1"},"action":"read","resource":"doc"}}`},
		{"GetEffectivePermissions", (*IAMHandler).GetEffectivePermissions, http.MethodPost,
			`{"subject":{"id":"u1","name":"user1"},"resource_patterns":["orders://*"]}`},
	}
	for _, p := range policies {
		request := func() *http.Request { return notConfiguredPolicyRequest(p.method, p.body) }
		cases = append(cases,
			testCase{p.name + "/no getter", p.handle, request, noGetter, "policy engine not available"},
			testCase{p.name + "/nil component", p.handle, request, nilEngine, "policy engine not initialized"},
		)
	}

	audits := []struct {
		name      string
		handle    iamHandlerFunc
		request   func() *http.Request
		component string
	}{
		{"ListAuditEvents", (*IAMHandler).ListAuditEvents, func() *http.Request {
			return systemRequest(http.MethodGet, "/api/v1/iam/audit?tenant_id=t1", nil)
		}, "audit logger"},
		{"GetAuditEvent", (*IAMHandler).GetAuditEvent, func() *http.Request {
			r := systemRequest(http.MethodGet, "/api/v1/iam/audit/ev1?tenant_id=t1", nil)
			return withChiParams(r, map[string]string{"id": "ev1"})
		}, "audit logger"},
		// The admin manager is the first component this handler looks up.
		{"DeleteOldAuditEvents", (*IAMHandler).DeleteOldAuditEvents, func() *http.Request {
			return auditDeleteReq(70001)
		}, "admin manager"},
		{"RecordAuditEvent", (*IAMHandler).RecordAuditEvent, func() *http.Request {
			return tenantRequest("t1", http.MethodPost, "/api/v1/iam/audit",
				strings.NewReader(`{"tenant_id":"t1","event":{"action":"read"}}`))
		}, "audit logger"},
	}
	for _, a := range audits {
		cases = append(cases,
			testCase{a.name + "/no getter", a.handle, a.request, noGetter, a.component + " not available"},
			testCase{a.name + "/nil component", a.handle, a.request, nilAdminAndAudit, a.component + " not initialized"},
		)
	}

	// With an admin manager that grants the delete, DeleteOldAuditEvents goes
	// on to look up the audit logger.
	deleteRequest := func() *http.Request { return auditDeleteReq(70001) }
	cases = append(cases,
		testCase{"DeleteOldAuditEvents/no audit getter", (*IAMHandler).DeleteOldAuditEvents, deleteRequest,
			func(t *testing.T) service.QuicBaaS {
				return &mockServiceWithAdmin91{QuicBaaS: testutil.NewMockQuicBaaS(), mgr: newAuditDeleteAdmin(t)}
			}, "audit logger not available"},
		testCase{"DeleteOldAuditEvents/nil audit logger", (*IAMHandler).DeleteOldAuditEvents, deleteRequest,
			func(t *testing.T) service.QuicBaaS {
				return &adminAuditService{MockQuicBaaS: testutil.NewMockQuicBaaS(), admin: newAuditDeleteAdmin(t)}
			}, "audit logger not initialized"},
	)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler, cleanup := setupHandlerWithService(t, tc.service(t))
			defer cleanup()

			w := httptest.NewRecorder()
			tc.handle(handler, w, tc.request())

			assert.Equal(t, http.StatusServiceUnavailable, w.Code, "body: %s", w.Body.String())
			var got IAMAPIError
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got), "body: %s", w.Body.String())
			assert.Equal(t, ErrInternalError, got.Error)
			assert.Equal(t, tc.message, got.ErrorDescription)
		})
	}
}

// TestIAMHandlers_ComponentLookupError asserts that an error from a component
// getter stays a server fault: only a component that is not configured
// answers 503.
func TestIAMHandlers_ComponentLookupError(t *testing.T) {
	lookupErr := errors.New("component lookup failed")

	t.Run("ListPolicies", func(t *testing.T) {
		handler, cleanup := setupHandlerWithService(t,
			&mockServiceWithPolicies{QuicBaaS: testutil.NewMockQuicBaaS(), engineErr: lookupErr})
		defer cleanup()

		w := httptest.NewRecorder()
		handler.ListPolicies(w, notConfiguredPolicyRequest(http.MethodGet, ""))
		assert.Equal(t, http.StatusInternalServerError, w.Code, "body: %s", w.Body.String())
	})

	t.Run("ListAuditEvents", func(t *testing.T) {
		handler, cleanup := setupHandlerWithService(t,
			&mockServiceWithAudit{QuicBaaS: testutil.NewMockQuicBaaS(), loggerErr: lookupErr})
		defer cleanup()

		w := httptest.NewRecorder()
		handler.ListAuditEvents(w, systemRequest(http.MethodGet, "/api/v1/iam/audit?tenant_id=t1", nil))
		assert.Equal(t, http.StatusInternalServerError, w.Code, "body: %s", w.Body.String())
	})
}
