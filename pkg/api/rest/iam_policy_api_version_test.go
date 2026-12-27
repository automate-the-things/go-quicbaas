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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

const retiredPolicyAPIVersion = "iam.quicbaas.io/v1"

// TestPolicyAPIVersionRefusal submits a document under the retired
// apiVersion in every form the REST policy routes read, and finds a 400
// naming the apiVersion it needs and an unchanged store.
func TestPolicyAPIVersionRefusal(t *testing.T) {
	document := validPolicyDoc("p1")
	document.APIVersion = retiredPolicyAPIVersion
	document.Metadata.Description = "must not land"
	sdkBody := map[string]interface{}{
		"name": "p1",
		"spec_yaml": []byte("apiVersion: " + retiredPolicyAPIVersion + `
kind: Policy
metadata:
  name: p1
spec:
  rules:
    - name: r1
      effect: allow
      actions: ["read"]
      resources: ["/test/*"]
`),
	}
	simulation := map[string]interface{}{
		"policy":        document,
		"check_request": map[string]interface{}{"action": "read", "resource": "/test/x"},
	}

	tests := []struct {
		name   string
		body   interface{}
		stored bool
		handle func(*IAMHandler) http.HandlerFunc
	}{
		{"create document", document, false, func(h *IAMHandler) http.HandlerFunc { return h.CreatePolicy }},
		{"create spec_yaml", sdkBody, false, func(h *IAMHandler) http.HandlerFunc { return h.CreatePolicy }},
		{"update document", document, true, func(h *IAMHandler) http.HandlerFunc { return h.UpdatePolicy }},
		{"update spec_yaml", sdkBody, true, func(h *IAMHandler) http.HandlerFunc { return h.UpdatePolicy }},
		{"simulate document", simulation, false, func(h *IAMHandler) http.HandlerFunc { return h.SimulatePolicy }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine := iam.NewPolicyEngine(iam.PolicyEngineOptions{
				Storage:   iam.NewMemoryStorage(),
				Simulator: testPolicySimulator{},
			})
			handler, cleanup := setupPolicyHandlerWithEngine(t, engine)
			defer cleanup()
			params := map[string]string{"tenant_id": policyTenant, "policy_name": "p1"}
			if tt.stored {
				w := httptest.NewRecorder()
				handler.CreatePolicy(w, policyRequest(t, http.MethodPost, "/x", validPolicyDoc("p1"), params))
				require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
			}

			w := httptest.NewRecorder()
			tt.handle(handler)(w, policyRequest(t, http.MethodPost, "/x", tt.body, params))
			assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
			assert.Contains(t, w.Body.String(), iam.PolicyYAMLAPIVersion)

			stored, err := engine.GetPolicy(context.Background(), policyTenant, "p1")
			if !tt.stored {
				assert.Error(t, err, "a refused document was stored")
				return
			}
			require.NoError(t, err)
			assert.Empty(t, stored.Metadata.Description, "a refused document changed the stored policy")
		})
	}
}

// Validate reports a document it would refuse, in the way it reports every
// other fault of a document.
func TestValidatePolicyReportsAPIVersion(t *testing.T) {
	handler, cleanup := setupPolicyHandler(t)
	defer cleanup()
	document := validPolicyDoc("p1")
	document.APIVersion = retiredPolicyAPIVersion

	w := httptest.NewRecorder()
	handler.ValidatePolicy(w, policyRequest(t, http.MethodPost, "/x", document,
		map[string]string{"tenant_id": policyTenant}))
	assert.Contains(t, w.Body.String(), iam.PolicyYAMLAPIVersion)
	assert.False(t, strings.Contains(w.Body.String(), `"valid":true`), "body: %s", w.Body.String())
}
