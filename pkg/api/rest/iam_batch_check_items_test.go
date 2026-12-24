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
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// mixedBatchDenialError is the denial the mixed-batch authorizer returns.
type mixedBatchDenialError struct{ subject, action, resource string }

func (e *mixedBatchDenialError) Error() string {
	return "denied: " + e.subject + " " + e.action + " " + e.resource
}

// mixedBatchCall is one decision the mixed-batch authorizer was asked for.
type mixedBatchCall struct{ subject, tenant, action, resource string }

// mixedBatchAuthorizer records every decision and allows only alice reading
// a doc- resource.
type mixedBatchAuthorizer struct {
	mu    sync.Mutex
	calls []mixedBatchCall
}

func (a *mixedBatchAuthorizer) Authorize(_ context.Context, subject *iam.Subject, resource, action string) error {
	a.mu.Lock()
	a.calls = append(a.calls, mixedBatchCall{subject: subject.ID, tenant: subject.TenantID, action: action, resource: resource})
	a.mu.Unlock()
	if subject.ID == "alice" && action == "read" && strings.HasPrefix(resource, "doc-") {
		return nil
	}
	return &mixedBatchDenialError{subject: subject.ID, action: action, resource: resource}
}

// TestBatchCheckAccess_MixedItems proves every check of a batch is decided
// with its own subject, action and resource, and answered in order.
func TestBatchCheckAccess_MixedItems(t *testing.T) {
	authz := &mixedBatchAuthorizer{}
	handler, cleanup := setupPolicyHandlerWithEngine(t, iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage:        iam.NewMemoryStorage(),
		RBACAuthorizer: authz,
	}))
	defer cleanup()

	alice := iam.Subject{ID: "alice", TenantID: policyTenant, Authenticated: true}
	bob := iam.Subject{ID: "bob", TenantID: policyTenant, Authenticated: true}
	body := map[string]interface{}{
		"checks": []iam.CheckRequest{
			{Subject: alice, Action: "read", Resource: "doc-1"},
			{Subject: bob, Action: "read", Resource: "doc-1"},
			{Subject: alice, Action: "delete", Resource: "doc-1"},
			{Subject: alice, Action: "read", Resource: "doc-2"},
		},
	}
	req := policyRequest(t, http.MethodPost, "/api/v1/iam/check/batch", body, nil)
	req = req.WithContext(tenantctx.WithTenant(req.Context(), policyTenant))
	w := httptest.NewRecorder()
	handler.BatchCheckAccess(w, req)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var resp struct {
		Results []iam.CheckResponse `json:"results"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	allowed := make([]bool, 0, len(resp.Results))
	for _, r := range resp.Results {
		allowed = append(allowed, r.Allowed)
	}
	assert.Equal(t, []bool{true, false, false, true}, allowed)

	authz.mu.Lock()
	defer authz.mu.Unlock()
	assert.Equal(t, []mixedBatchCall{
		{subject: "alice", tenant: policyTenant, action: "read", resource: "doc-1"},
		{subject: "bob", tenant: policyTenant, action: "read", resource: "doc-1"},
		{subject: "alice", tenant: policyTenant, action: "delete", resource: "doc-1"},
		{subject: "alice", tenant: policyTenant, action: "read", resource: "doc-2"},
	}, authz.calls)
}
