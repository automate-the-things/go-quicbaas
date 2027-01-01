//go:build rest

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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

const replacementSpecYAML = `subjects:
  authenticated: true
rules:
  - name: allow-write
    effect: allow
    actions: [write]
    resources: ["/test/*"]
`

var p1Params = map[string]string{"tenant_id": policyTenant, "policy_name": "p1"}

// setupStoredPolicy serves the IAM handlers over a fresh engine holding p1
// with a description, labels and priority, and returns p1 as stored.
func setupStoredPolicy(t *testing.T) (*IAMHandler, *iam.PolicyEngine, *iam.Policy) {
	t.Helper()
	engine := iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage:   iam.NewMemoryStorage(),
		Simulator: testPolicySimulator{},
	})
	handler, cleanup := setupPolicyHandlerWithEngine(t, engine)
	t.Cleanup(cleanup)

	doc := validPolicyDoc("p1")
	doc.Metadata.Description = "stored description"
	doc.Metadata.Labels = map[string]string{"team": "a"}
	doc.Metadata.Priority = 40
	w := httptest.NewRecorder()
	handler.CreatePolicy(w, policyRequest(t, http.MethodPost, "/x", doc,
		map[string]string{"tenant_id": policyTenant}))
	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	stored, err := engine.GetPolicy(context.Background(), policyTenant, "p1")
	require.NoError(t, err)
	return handler, engine, stored
}

func updateP1(t *testing.T, handler *IAMHandler, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	handler.UpdatePolicy(w, policyRequest(t, http.MethodPut, "/x", body, p1Params))
	return w
}

// TestUpdatePolicy_SDKSpecYAMLKeepsMetadata: a spec_yaml-only SDK update
// replaces the rules and keeps the stored description, labels, priority
// and created time.
func TestUpdatePolicy_SDKSpecYAMLKeepsMetadata(t *testing.T) {
	handler, engine, before := setupStoredPolicy(t)

	w := updateP1(t, handler, map[string]interface{}{"spec_yaml": []byte(replacementSpecYAML)})
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	after, err := engine.GetPolicy(context.Background(), policyTenant, "p1")
	require.NoError(t, err)
	require.Len(t, after.Spec.Rules, 1)
	assert.Equal(t, "allow-write", after.Spec.Rules[0].Name)
	assert.Equal(t, "stored description", after.Metadata.Description)
	assert.Equal(t, map[string]string{"team": "a"}, after.Metadata.Labels)
	assert.Equal(t, 40, after.Metadata.Priority)
	assert.True(t, before.Metadata.Created.Equal(after.Metadata.Created),
		"created %v became %v", before.Metadata.Created, after.Metadata.Created)
}

// TestUpdatePolicy_SDKDocumentMetadataBeatsStored: metadata the spec_yaml
// document sets wins over the stored value, and a field the body sends wins
// over the document.
func TestUpdatePolicy_SDKDocumentMetadataBeatsStored(t *testing.T) {
	handler, engine, _ := setupStoredPolicy(t)
	document := `apiVersion: iam.quicbaas.automatethethings.com/v1
kind: Policy
metadata:
  name: p1
  description: document description
  priority: 9
spec:
` + indent(replacementSpecYAML)

	w := updateP1(t, handler, map[string]interface{}{"spec_yaml": []byte(document), "priority": 3})
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	after, err := engine.GetPolicy(context.Background(), policyTenant, "p1")
	require.NoError(t, err)
	assert.Equal(t, "document description", after.Metadata.Description)
	assert.Equal(t, 3, after.Metadata.Priority)
	assert.Equal(t, map[string]string{"team": "a"}, after.Metadata.Labels)
}

// TestUpdatePolicy_SDKMetadataOnlyKeepsSpec: an SDK update with metadata
// and no spec_yaml changes the metadata and keeps the stored rules.
func TestUpdatePolicy_SDKMetadataOnlyKeepsSpec(t *testing.T) {
	handler, engine, before := setupStoredPolicy(t)

	w := updateP1(t, handler, map[string]interface{}{
		"description": "new description",
		"labels":      map[string]string{"tier": "gold"},
		"priority":    5,
	})
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	after, err := engine.GetPolicy(context.Background(), policyTenant, "p1")
	require.NoError(t, err)
	assert.Equal(t, before.Spec, after.Spec)
	assert.Equal(t, "new description", after.Metadata.Description)
	assert.Equal(t, map[string]string{"tier": "gold"}, after.Metadata.Labels)
	assert.Equal(t, 5, after.Metadata.Priority)
	assert.True(t, before.Metadata.Created.Equal(after.Metadata.Created))
}

// TestUpdatePolicy_SDKExplicitEmptyClears: an empty description, empty
// labels and priority 0 the body sends are stored as such, with and
// without a spec_yaml whose document sets them.
func TestUpdatePolicy_SDKExplicitEmptyClears(t *testing.T) {
	document := `apiVersion: iam.quicbaas.automatethethings.com/v1
kind: Policy
metadata:
  name: p1
  description: document description
  priority: 9
  labels:
    doc: "yes"
spec:
` + indent(replacementSpecYAML)
	for name, body := range map[string]map[string]interface{}{
		"metadata only": {"description": "", "labels": map[string]string{}, "priority": 0},
		"with spec_yaml": {"description": "", "labels": map[string]string{}, "priority": 0,
			"spec_yaml": []byte(document)},
	} {
		t.Run(name, func(t *testing.T) {
			handler, engine, _ := setupStoredPolicy(t)

			w := updateP1(t, handler, body)
			require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

			after, err := engine.GetPolicy(context.Background(), policyTenant, "p1")
			require.NoError(t, err)
			assert.Empty(t, after.Metadata.Description)
			assert.Empty(t, after.Metadata.Labels)
			assert.Zero(t, after.Metadata.Priority)
		})
	}
}

// TestUpdatePolicy_SDKMetadataOnlyRefusesRules: rules have no form in an
// SDK update but spec_yaml, so a metadata update that carries them is
// refused and stores nothing.
func TestUpdatePolicy_SDKMetadataOnlyRefusesRules(t *testing.T) {
	handler, _, _ := setupStoredPolicy(t)
	before := getPolicyBody(t, handler, "p1")

	w := updateP1(t, handler, map[string]interface{}{
		"description": "x",
		"rules":       []map[string]interface{}{{"name": "r"}},
	})
	assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
	assert.JSONEq(t, before, getPolicyBody(t, handler, "p1"))
}

// TestUpdatePolicy_SDKUnknownPolicyIsNotFound: an SDK update of a policy
// that does not exist stays 404.
func TestUpdatePolicy_SDKUnknownPolicyIsNotFound(t *testing.T) {
	handler, cleanup := setupPolicyHandler(t)
	defer cleanup()

	w := httptest.NewRecorder()
	handler.UpdatePolicy(w, policyRequest(t, http.MethodPut, "/x",
		map[string]interface{}{"description": "x"},
		map[string]string{"tenant_id": policyTenant, "policy_name": "missing"}))
	assert.Equal(t, http.StatusNotFound, w.Code, "body: %s", w.Body.String())
}

// TestUpdatePolicy_MetadataOnlyRefusedForFlaggedRecord: a record that
// failed to load can only be repaired by a spec_yaml, so a metadata-only
// update is refused and the record is left as it was.
func TestUpdatePolicy_MetadataOnlyRefusedForFlaggedRecord(t *testing.T) {
	handler, engine := setupFlaggedPolicyHandler(t)

	w := httptest.NewRecorder()
	handler.UpdatePolicy(w, policyRequest(t, http.MethodPut, "/x",
		map[string]interface{}{"description": "x"}, flaggedPolicyParams))
	assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())

	flagged, err := engine.GetPolicy(context.Background(), policyTenant, "p1")
	require.NoError(t, err)
	require.NotNil(t, flagged.LoadError, "the flagged record must be left as it was")
	assert.Equal(t, []string{"spec.rules[0].bogus"}, flagged.LoadError.UnknownKeys)

	w = httptest.NewRecorder()
	handler.UpdatePolicy(w, policyRequest(t, http.MethodPut, "/x",
		map[string]interface{}{"spec_yaml": []byte(replacementSpecYAML)}, flaggedPolicyParams))
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	repaired, err := engine.GetPolicy(context.Background(), policyTenant, "p1")
	require.NoError(t, err)
	assert.Nil(t, repaired.LoadError)
}

// indent indents each line of s by two spaces, to nest a spec under spec:.
func indent(s string) string {
	out := "  "
	for i := 0; i < len(s); i++ {
		out += string(s[i])
		if s[i] == '\n' && i < len(s)-1 {
			out += "  "
		}
	}
	return out
}
