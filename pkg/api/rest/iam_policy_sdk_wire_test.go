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
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	resttransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
)

// wirePolicySpec holds when and unless conditions, which the SDK's Rule has
// no field for: only spec_yaml carries them.
const wirePolicySpec = `rules:
  - name: r1
    effect: allow
    actions: ["read"]
    resources: ["doc/*"]
    when:
      - expression: "subject.attributes.team == 'a'"
    unless:
      - expression: "resource.attributes.locked == true"
`

// newPolicyWireClient serves this package's real router over a fresh policy
// engine to an authenticated policyTenant caller, and returns the SDK's
// policy client on the REST transport.
func newPolicyWireClient(t *testing.T) iamsdk.PolicyClient {
	t.Helper()
	handler, cleanup := setupPolicyHandlerWithEngine(t, iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage:   iam.NewMemoryStorage(),
		Simulator: testPolicySimulator{},
	}))
	t.Cleanup(cleanup)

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

// TestSDKRESTPolicy_ReadsCarrySpecYAML: a policy created over the SDK's REST
// transport reads back whole in SpecYAML with Get and with List, and the
// document a read returns can be stored again.
func TestSDKRESTPolicy_ReadsCarrySpecYAML(t *testing.T) {
	client := newPolicyWireClient(t)
	ctx := context.Background()

	requireDocument := func(step string, p *iamsdk.Policy, description string) {
		t.Helper()
		require.NotEmpty(t, p.SpecYAML, "%s: SpecYAML is empty", step)
		parsed, err := iam.ParsePolicyYAML(p.SpecYAML, iam.PolicyMetadata{Tenant: policyTenant})
		require.NoError(t, err, "%s: SpecYAML does not parse", step)
		require.Equal(t, "cond", parsed.Metadata.Name, step)
		require.Equal(t, description, parsed.Metadata.Description, step)
		require.Len(t, parsed.Spec.Rules, 1, step)
		rule := parsed.Spec.Rules[0]
		require.Equal(t, []string{"read"}, rule.Actions, step)
		require.Len(t, rule.When, 1, "%s: when lost", step)
		require.Equal(t, "subject.attributes.team == 'a'", rule.When[0].Expression, step)
		require.Len(t, rule.Unless, 1, "%s: unless lost", step)
		require.Equal(t, "resource.attributes.locked == true", rule.Unless[0].Expression, step)
	}

	created, err := client.Create(ctx, policyTenant, &iamsdk.CreatePolicyRequest{
		Name: "cond", Description: "first", SpecYAML: []byte(wirePolicySpec),
	})
	require.NoError(t, err)
	requireDocument("create", created, "first")

	got, err := client.Get(ctx, policyTenant, "cond")
	require.NoError(t, err)
	requireDocument("get", got, "first")

	listed, err := client.List(ctx, policyTenant, &iamsdk.ListPoliciesRequest{})
	require.NoError(t, err)
	require.Len(t, listed.Policies, 1)
	requireDocument("list", &listed.Policies[0], "first")

	description := "second"
	updated, err := client.Update(ctx, policyTenant, "cond", &iamsdk.UpdatePolicyRequest{
		Description: &description, SpecYAML: got.SpecYAML,
	})
	require.NoError(t, err)
	requireDocument("update", updated, "second")
	got, err = client.Get(ctx, policyTenant, "cond")
	require.NoError(t, err)
	requireDocument("get after update", got, "second")
}
