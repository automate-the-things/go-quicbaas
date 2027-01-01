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
	"net/http"
	"net/http/httptest"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	resttransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
)

const conditionalSpecYAML = `subjects:
  authenticated: true
rules:
  - name: read-team-docs
    effect: allow
    actions: [read]
    resources: ["/doc/*"]
    when:
      - expression: "subject.attributes.team == 'a'"
    unless:
      - expression: "resource.attributes.locked == true"
`

// newPolicyWireClient returns the SDK policy client over the REST transport,
// driven against the real router of the handler's server as an authenticated
// policyTenant caller.
func newPolicyWireClient(t *testing.T, handler *IAMHandler) iamsdk.PolicyClient {
	t.Helper()
	caller := &qrdbsdk.Identity{Subject: "policy-admin", TenantID: policyTenant}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := qrdbsdk.WithIdentity(tenantctx.WithTenant(r.Context(), policyTenant), caller)
		handler.server.router.ServeHTTP(w, r.WithContext(ctx))
	}))
	t.Cleanup(srv.Close)
	tr, err := resttransport.New(&sdktransport.Config{Address: srv.URL},
		resttransport.WithDefaultTenant(policyTenant))
	require.NoError(t, err)
	return iamsdk.NewPolicyClient(tr)
}

// requireStoredDocument parses a read's SpecYAML and requires it to be the
// stored policy, conditions included.
func requireStoredDocument(t *testing.T, step string, specYAML []byte, stored *iam.Policy) {
	t.Helper()
	require.NotEmpty(t, specYAML, "%s: SpecYAML is empty", step)
	parsed, err := iam.ParsePolicyYAML(specYAML, iam.PolicyMetadata{Tenant: policyTenant})
	require.NoError(t, err, "%s: SpecYAML does not parse", step)
	require.Equal(t, stored.Spec, parsed.Spec, step)
	require.Equal(t, stored.Metadata.Name, parsed.Metadata.Name, step)
}

// TestSDKRESTPolicyRead_CarriesStoredDocument: get and list over REST return
// the stored policy document, and storing it again changes nothing.
func TestSDKRESTPolicyRead_CarriesStoredDocument(t *testing.T) {
	ctx := context.Background()
	engine := iam.NewPolicyEngine(iam.PolicyEngineOptions{Storage: iam.NewMemoryStorage()})
	handler, cleanup := setupPolicyHandlerWithEngine(t, engine)
	t.Cleanup(cleanup)
	client := newPolicyWireClient(t, handler)

	created, err := client.Create(ctx, policyTenant, &iamsdk.CreatePolicyRequest{
		Name:        "cond",
		Description: "team documents",
		Priority:    40,
		Labels:      map[string]string{"team": "a"},
		SpecYAML:    []byte(conditionalSpecYAML),
	})
	require.NoError(t, err)
	stored, err := engine.GetPolicy(ctx, policyTenant, "cond")
	require.NoError(t, err)
	before := *stored
	require.Len(t, before.Spec.Rules, 1)
	require.Len(t, before.Spec.Rules[0].When, 1)
	require.Len(t, before.Spec.Rules[0].Unless, 1)

	requireStoredDocument(t, "create", created.SpecYAML, &before)

	got, err := client.Get(ctx, policyTenant, "cond")
	require.NoError(t, err)
	requireStoredDocument(t, "get", got.SpecYAML, &before)

	listed, err := client.List(ctx, policyTenant, &iamsdk.ListPoliciesRequest{})
	require.NoError(t, err)
	require.Len(t, listed.Policies, 1)
	requireStoredDocument(t, "list", listed.Policies[0].SpecYAML, &before)

	updated, err := client.Update(ctx, policyTenant, "cond", &iamsdk.UpdatePolicyRequest{SpecYAML: got.SpecYAML})
	require.NoError(t, err)
	requireStoredDocument(t, "update", updated.SpecYAML, &before)
	after, err := engine.GetPolicy(ctx, policyTenant, "cond")
	require.NoError(t, err)
	assert.Equal(t, before.Spec, after.Spec)
	assert.True(t, before.Metadata.Created.Equal(after.Metadata.Created),
		"created %v became %v", before.Metadata.Created, after.Metadata.Created)
	// Only the updated time may move.
	wantMeta, gotMeta := before.Metadata, after.Metadata
	wantMeta.Created, wantMeta.Updated = gotMeta.Created, gotMeta.Updated
	assert.Equal(t, wantMeta, gotMeta)
}

// TestSDKRESTPolicyRead_FlaggedRecord: a record that failed to load carries a
// document without the refused values, as the embedded transport returns it.
func TestSDKRESTPolicyRead_FlaggedRecord(t *testing.T) {
	ctx := context.Background()
	handler, engine := setupFlaggedPolicyHandler(t)
	client := newPolicyWireClient(t, handler)
	flagged, err := engine.GetPolicy(ctx, policyTenant, "p1")
	require.NoError(t, err)

	got, err := client.Get(ctx, policyTenant, "p1")
	require.NoError(t, err)
	listed, err := client.List(ctx, policyTenant, &iamsdk.ListPoliciesRequest{})
	require.NoError(t, err)
	require.Len(t, listed.Policies, 1)

	for step, policy := range map[string]*iamsdk.Policy{"get": got, "list": &listed.Policies[0]} {
		require.NotEmpty(t, policy.SpecYAML, step)
		parsed, err := iam.ParsePolicyYAML(policy.SpecYAML, iam.PolicyMetadata{Tenant: policyTenant})
		require.NoError(t, err, step)
		assert.Equal(t, flagged.Metadata.Name, parsed.Metadata.Name, step)
		assert.Empty(t, parsed.Spec.Rules, step)
		assert.NotContains(t, string(policy.SpecYAML), "secret-value", step)
	}
}

// unencodableYAMLValue makes yaml.Marshal fail when it reaches the value.
type unencodableYAMLValue struct{}

type unencodableYAMLValueError struct{}

func (unencodableYAMLValueError) Error() string { return "value cannot be encoded" }

func (unencodableYAMLValue) MarshalYAML() (interface{}, error) {
	return nil, unencodableYAMLValueError{}
}

// TestNewPolicyReadView_EncodeErrorIsReported: a policy whose document does
// not encode is an error, never an answer without its document.
func TestNewPolicyReadView_EncodeErrorIsReported(t *testing.T) {
	policy := validPolicyDoc("p1")
	policy.Spec.Subjects.Match = map[string]interface{}{"bad": unencodableYAMLValue{}}

	_, err := newPolicyReadView(policy)

	var encodeErr *PolicyDocumentEncodeError
	require.ErrorAs(t, err, &encodeErr)
	assert.Equal(t, "p1", encodeErr.Name)
	require.ErrorIs(t, err, unencodableYAMLValueError{})
	assert.Contains(t, err.Error(), "spec_yaml of policy p1")
}
