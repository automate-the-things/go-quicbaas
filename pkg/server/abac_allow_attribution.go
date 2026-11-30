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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// abacAllowCandidate is one allow rule of the live ABAC policy set,
// compiled alone into a decorator over denyAllAuthorizer: the decorator
// allows a request exactly when that one rule grants it.
type abacAllowCandidate struct {
	policy     string
	rule       string
	authorizer qrdbsdk.Authorizer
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
// policies, in policy and rule order. A rule that does not compile alone is
// skipped: it names nothing, and the decision is qrdb's either way.
func newABACAllowAttribution(policies []*qrdbsdk.ABACPolicy) *abacAllowAttribution {
	attribution := &abacAllowAttribution{}
	for _, policy := range policies {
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
				policy:     policy.Metadata.Name,
				rule:       rule.Name,
				authorizer: authorizer,
			})
		}
	}
	return attribution
}

// allowedBy returns the policy and rule of the first candidate that grants
// identity the action on resource in ctx's tenant, or empty strings when no
// ABAC rule grants it (an RBAC allow).
func (a *abacAllowAttribution) allowedBy(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) (string, string) {
	if a == nil {
		return "", ""
	}
	for _, candidate := range a.candidates {
		if candidate.authorizer.Authorize(ctx, identity, resource, action) == nil {
			return candidate.policy, candidate.rule
		}
	}
	return "", ""
}
