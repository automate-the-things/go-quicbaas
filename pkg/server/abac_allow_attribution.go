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

package server

import (
	"context"
	"sort"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// abacAllowCandidate is one allow rule of the live ABAC policy set,
// compiled alone into a decorator over denyAllAuthorizer: the decorator
// allows a request exactly when that one rule grants it.
type abacAllowCandidate struct {
	tenant         string
	policyIndex    int
	policyPriority int
	rulePriority   int
	policy         string
	rule           string
	authorizer     qrdbsdk.Authorizer
}

// abacAllowAttribution names the policy behind an ABAC allow. qrdb's live
// authorizer returns nil on an allow and names no policy (it names one only
// on an explicit deny), so the PEP check consults this mirror of the live
// policy set, one candidate per allow rule, after qrdb has allowed the
// request. It never decides a request; it only names the decider.
type abacAllowAttribution struct {
	candidates []abacAllowCandidate
}

// newABACAllowAttribution compiles one candidate per allow rule of
// policies, ordered as the evaluator orders allow rules. A rule that does not compile alone is
// skipped: it names nothing, and the decision is qrdb's either way.
func newABACAllowAttribution(policies []*qrdbsdk.ABACPolicy) *abacAllowAttribution {
	attribution := &abacAllowAttribution{}
	for policyIndex, policy := range policies {
		if policy == nil {
			continue
		}
		for _, rule := range policy.Spec.Rules {
			if rule.Effect != qrdbsdk.ABACEffectAllow {
				continue
			}
			single := *policy
			single.Spec.Rules = []qrdbsdk.ABACRule{rule}
			authorizer, err := qrdbsdk.DecorateAuthorizer(denyAllAuthorizer{},
				qrdbsdk.ABACWithPolicies([]*qrdbsdk.ABACPolicy{&single}))
			if err != nil {
				continue
			}
			attribution.candidates = append(attribution.candidates, abacAllowCandidate{
				tenant:         policy.Metadata.Tenant,
				policyIndex:    policyIndex,
				policyPriority: policy.Metadata.Priority,
				rulePriority:   rule.Priority,
				policy:         policy.Metadata.Name,
				rule:           rule.Name,
				authorizer:     authorizer,
			})
		}
	}
	// Order the candidates as the evaluator orders allow rules within one
	// tenant: policies by descending priority, the rules of a policy by
	// descending priority. The sort is stable, so ties keep storage order.
	sort.SliceStable(attribution.candidates, func(i, j int) bool {
		a, b := attribution.candidates[i], attribution.candidates[j]
		if a.policyPriority != b.policyPriority {
			return a.policyPriority > b.policyPriority
		}
		if a.policyIndex != b.policyIndex {
			return a.policyIndex < b.policyIndex
		}
		return a.rulePriority > b.rulePriority
	})
	return attribution
}

// allowedBy returns the policy and rule of the first candidate, in the
// evaluator's order, that grants identity the action on resource in ctx's
// tenant, or empty strings when no
// ABAC rule grants it (an RBAC allow).
func (a *abacAllowAttribution) allowedBy(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) (string, string) {
	_, policy, rule := a.grantedBy(ctx, identity, resource, action)
	return policy, rule
}

// grantedBy is allowedBy that also returns the tenant the granting policy
// belongs to (empty when no ABAC rule grants the request), so the caller
// can withhold another tenant's policy names.
func (a *abacAllowAttribution) grantedBy(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) (string, string, string) {
	if a == nil {
		return "", "", ""
	}
	// The evaluator consults the request's target tenant (an unbound or
	// empty tenant is the system tenant) before the system tenant's
	// platform-wide policies; when the target is the system tenant the two
	// sets are the same and are consulted once.
	target, _ := qrdbsdk.TenantFromContext(ctx)
	target = qrdbsdk.NormalizeTenantID(target)
	tenants := []string{target}
	if !qrdbsdk.IsSystemTenant(target) {
		tenants = append(tenants, qrdbsdk.SystemTenantID)
	}
	for _, tenantID := range tenants {
		for _, candidate := range a.candidates {
			if candidate.tenant != tenantID {
				continue
			}
			if candidate.authorizer.Authorize(ctx, identity, resource, action) == nil {
				return candidate.tenant, candidate.policy, candidate.rule
			}
		}
	}
	return "", "", ""
}
