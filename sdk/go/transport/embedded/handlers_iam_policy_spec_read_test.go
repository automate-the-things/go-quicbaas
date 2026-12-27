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

package embedded

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

const conditionalPolicySpec = `rules:
  - name: r1
    effect: allow
    actions: ["read"]
    resources: ["doc/*"]
    when:
      - expression: "subject.attributes.team == 'a'"
    unless:
      - expression: "resource.attributes.locked == true"
`

// assertConditionsInSpecYAML parses the read's SpecYAML and requires the
// rule's when and unless conditions: a conditional policy must never read
// back as an unconditional one.
func assertConditionsInSpecYAML(t *testing.T, step string, p *iamsdk.Policy) {
	t.Helper()
	require.NotEmpty(t, p.SpecYAML, "%s: SpecYAML is empty", step)
	parsed, err := iam.ParsePolicyYAML(p.SpecYAML, iam.PolicyMetadata{Tenant: policyConditionsTenant})
	require.NoError(t, err, "%s: SpecYAML does not parse", step)
	require.Len(t, parsed.Spec.Rules, 1, step)
	rule := parsed.Spec.Rules[0]
	require.Len(t, rule.When, 1, "%s: when lost", step)
	assert.Equal(t, "subject.attributes.team == 'a'", rule.When[0].Expression, step)
	require.Len(t, rule.Unless, 1, "%s: unless lost", step)
	assert.Equal(t, "resource.attributes.locked == true", rule.Unless[0].Expression, step)
	assert.Equal(t, "cond", parsed.Metadata.Name, step)
}

// TestEmbeddedPolicyRead_SpecYAMLCarriesConditions: create, get, list and
// update through the embedded handlers all return the stored policy whole
// in SpecYAML, with each rule's when and unless.
func TestEmbeddedPolicyRead_SpecYAMLCarriesConditions(t *testing.T) {
	ctx := context.Background()
	svc := newPolicyStoreTestService(t)

	created, err := handleIAMPolicyCreate(ctx, svc, &policyCreateEnvelope{
		TenantID: policyConditionsTenant,
		Request:  &iamsdk.CreatePolicyRequest{Name: "cond", SpecYAML: []byte(conditionalPolicySpec)},
	})
	require.NoError(t, err)
	assertConditionsInSpecYAML(t, "create", created.(*iamsdk.Policy))

	got, err := handleIAMPolicyGet(ctx, svc,
		&policyGetEnvelope{TenantID: policyConditionsTenant, PolicyName: "cond"})
	require.NoError(t, err)
	assertConditionsInSpecYAML(t, "get", got.(*iamsdk.Policy))

	listed, err := handleIAMPolicyList(ctx, svc, &policyLookupEnvelope{TenantID: policyConditionsTenant})
	require.NoError(t, err)
	list := listed.(*iamsdk.ListPoliciesResponse)
	require.Len(t, list.Policies, 1)
	assertConditionsInSpecYAML(t, "list", &list.Policies[0])

	updated, err := handleIAMPolicyUpdate(ctx, svc, &policyUpdateEnvelope{
		TenantID:   policyConditionsTenant,
		PolicyName: "cond",
		Request:    &iamsdk.UpdatePolicyRequest{Description: strPtr("changed")},
	})
	require.NoError(t, err)
	up := updated.(*iamsdk.Policy)
	assert.Equal(t, "changed", up.Description)
	assertConditionsInSpecYAML(t, "update", up)
}
