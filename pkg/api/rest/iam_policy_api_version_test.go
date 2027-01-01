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

// retiredPolicyAPIVersions are the names no submitted document may carry any
// more.
var retiredPolicyAPIVersions = []string{"iam.quicbaas.io/v1", "abac.quicbaas.io/v1"}

// policyAPIVersionCase submits a document in one form a REST policy route
// reads.
type policyAPIVersionCase struct {
	name   string
	body   interface{}
	stored bool // the policy exists before the request
	writes bool // an accepted request stores the policy
	handle func(*IAMHandler) http.HandlerFunc
}

// policyAPIVersionCases returns every form the REST policy routes read, each
// with a document under apiVersion.
func policyAPIVersionCases(apiVersion string) []policyAPIVersionCase {
	document := validPolicyDoc("p1")
	document.APIVersion = apiVersion
	document.Metadata.Description = "submitted"
	sdkBody := map[string]interface{}{
		"name": "p1",
		"spec_yaml": []byte("apiVersion: " + apiVersion + `
kind: Policy
metadata:
  name: p1
  description: submitted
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
	return []policyAPIVersionCase{
		{"create document", document, false, true, func(h *IAMHandler) http.HandlerFunc { return h.CreatePolicy }},
		{"create spec_yaml", sdkBody, false, true, func(h *IAMHandler) http.HandlerFunc { return h.CreatePolicy }},
		{"update document", document, true, true, func(h *IAMHandler) http.HandlerFunc { return h.UpdatePolicy }},
		{"update spec_yaml", sdkBody, true, true, func(h *IAMHandler) http.HandlerFunc { return h.UpdatePolicy }},
		{"simulate document", simulation, false, false, func(h *IAMHandler) http.HandlerFunc { return h.SimulatePolicy }},
	}
}

// run sends the request and returns the response and the policy then stored.
func (tt policyAPIVersionCase) run(t *testing.T) (*httptest.ResponseRecorder, *iam.Policy, error) {
	t.Helper()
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
	stored, err := engine.GetPolicy(context.Background(), policyTenant, "p1")
	return w, stored, err
}

// TestPolicyAPIVersionRefusal submits a document under each retired
// apiVersion in every form the REST policy routes read, and finds a 400
// naming the ones it accepts and an unchanged store.
func TestPolicyAPIVersionRefusal(t *testing.T) {
	for _, apiVersion := range retiredPolicyAPIVersions {
		for _, tt := range policyAPIVersionCases(apiVersion) {
			t.Run(apiVersion+" "+tt.name, func(t *testing.T) {
				w, stored, err := tt.run(t)
				assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
				assert.Contains(t, w.Body.String(), iam.PolicyYAMLAPIVersion)
				assert.Contains(t, w.Body.String(), iam.PolicyYAMLABACAPIVersion)
				if !tt.stored {
					assert.Error(t, err, "a refused document was stored")
					return
				}
				require.NoError(t, err)
				assert.Empty(t, stored.Metadata.Description, "a refused document changed the stored policy")
			})
		}
	}
}

// A document under the abac name is accepted in every form, and stored with
// that name.
func TestPolicyAcceptsTheABACAPIVersion(t *testing.T) {
	for _, tt := range policyAPIVersionCases(iam.PolicyYAMLABACAPIVersion) {
		t.Run(tt.name, func(t *testing.T) {
			w, stored, err := tt.run(t)
			require.Less(t, w.Code, http.StatusMultipleChoices, "body: %s", w.Body.String())
			if !tt.writes {
				return
			}
			require.NoError(t, err)
			assert.Equal(t, iam.PolicyYAMLABACAPIVersion, stored.APIVersion)
			assert.Equal(t, "submitted", stored.Metadata.Description)
		})
	}
}

// Validate reports a document it would refuse, in the way it reports every
// other fault of a document.
func TestValidatePolicyReportsAPIVersion(t *testing.T) {
	handler, cleanup := setupPolicyHandler(t)
	defer cleanup()
	validate := func(apiVersion string) string {
		document := validPolicyDoc("p1")
		document.APIVersion = apiVersion
		w := httptest.NewRecorder()
		handler.ValidatePolicy(w, policyRequest(t, http.MethodPost, "/x", document,
			map[string]string{"tenant_id": policyTenant}))
		return w.Body.String()
	}

	for _, apiVersion := range retiredPolicyAPIVersions {
		body := validate(apiVersion)
		assert.Contains(t, body, iam.PolicyYAMLAPIVersion)
		assert.False(t, strings.Contains(body, `"valid":true`), "body: %s", body)
	}
	assert.Contains(t, validate(iam.PolicyYAMLABACAPIVersion), `"valid":true`)
}
