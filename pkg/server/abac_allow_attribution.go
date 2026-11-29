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

package server

import (
	"context"
	"sort"
	"sync/atomic"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// allowRuleProbe is one allow rule of the live ABAC policy set, held as a
// scratch qrdb decorator scoped to that one rule over the deny-all inner
// authorizer: its Authorize returns nil exactly when that rule matches.
type allowRuleProbe struct {
	policy     string
	rule       string
	authorizer qrdbsdk.Authorizer
}

// allowRuleIndex holds the probes of the live set by policy tenant, each
// tenant's in the order qrdb's evaluator tries its allow rules: policies by
// descending priority (stable), then each policy's rules by descending
// priority.
type allowRuleIndex map[string][]allowRuleProbe

// qrdbAllowAttributor implements iam.AllowAttributor. qrdb's ABAC decorator
// returns nil on an allow and names no policy, so after qrdb has allowed a
// request this names the first allow rule qrdb itself would have matched:
// the target tenant's policies, then the system tenant's. An allow decides
// only when no deny rule matched anywhere, so for an allowed request the
// first matching allow rule is the one that decided it; when none matches,
// RBAC granted the request and no policy is named. It never decides: it is
// consulted only after an allow and only fills MatchedPolicy/MatchedRule.
type qrdbAllowAttributor struct {
	index atomic.Pointer[allowRuleIndex]
}

// newQRDBAllowAttributor builds the attributor qrdbABACSync keeps in step
// with every reload.
func newQRDBAllowAttributor() *qrdbAllowAttributor {
	return &qrdbAllowAttributor{}
}

// Compile-time interface check.
var _ iam.AllowAttributor = (*qrdbAllowAttributor)(nil)

// store replaces the probes with those of policies, the set the live
// decorator just accepted.
func (a *qrdbAllowAttributor) store(policies []*qrdbsdk.ABACPolicy) {
	index := buildAllowRuleIndex(policies)
	a.index.Store(&index)
}

// AttributeAllow names the policy and rule whose allow rule decided req, in
// the tenant ctx binds (the system tenant when none is bound), as qrdb's
// decorator resolves it. Two empty strings mean no ABAC allow rule matches.
func (a *qrdbAllowAttributor) AttributeAllow(ctx context.Context, req *iam.CheckRequest) (policy, rule string) {
	index := a.index.Load()
	if index == nil || req == nil {
		return "", ""
	}
	target, ok := qrdbsdk.TenantFromContext(ctx)
	if !ok {
		target = qrdbsdk.SystemTenantID
	}
	tenants := []string{target}
	if target != qrdbsdk.SystemTenantID {
		tenants = append(tenants, qrdbsdk.SystemTenantID)
	}
	identity := subjectToABACIdentity(&req.Subject)
	for _, tenantID := range tenants {
		for _, probe := range (*index)[tenantID] {
			if probe.authorizer.Authorize(ctx, identity, req.Resource, req.Action) == nil {
				return probe.policy, probe.rule
			}
		}
	}
	return "", ""
}

// buildAllowRuleIndex groups the allow rules of policies by tenant in qrdb's
// evaluation order.
func buildAllowRuleIndex(policies []*qrdbsdk.ABACPolicy) allowRuleIndex {
	byTenant := make(map[string][]*qrdbsdk.ABACPolicy)
	for _, p := range policies {
		if p == nil {
			continue
		}
		byTenant[p.Metadata.Tenant] = append(byTenant[p.Metadata.Tenant], p)
	}
	index := make(allowRuleIndex, len(byTenant))
	for tenantID, list := range byTenant {
		sort.SliceStable(list, func(i, j int) bool {
			return list[i].Metadata.Priority > list[j].Metadata.Priority
		})
		for _, p := range list {
			index[tenantID] = append(index[tenantID], allowRuleProbes(p)...)
		}
	}
	return index
}

// allowRuleProbes returns one probe per allow rule of p, in descending rule
// priority. Deny rules get none: an allowed request matched no deny rule.
// A rule the scratch decorator cannot compile gets no probe; the live set
// compiled it, so this only drops a name, never a decision.
func allowRuleProbes(p *qrdbsdk.ABACPolicy) []allowRuleProbe {
	rules := make([]qrdbsdk.ABACRule, 0, len(p.Spec.Rules))
	for _, r := range p.Spec.Rules {
		if r.Effect == qrdbsdk.ABACEffectAllow {
			rules = append(rules, r)
		}
	}
	sort.SliceStable(rules, func(i, j int) bool {
		return rules[i].Priority > rules[j].Priority
	})
	probes := make([]allowRuleProbe, 0, len(rules))
	for _, r := range rules {
		single := *p
		single.Spec.Rules = []qrdbsdk.ABACRule{r}
		authorizer, err := qrdbsdk.DecorateAuthorizer(denyAllAuthorizer{},
			qrdbsdk.ABACWithPolicies([]*qrdbsdk.ABACPolicy{&single}))
		if err != nil {
			continue
		}
		probes = append(probes, allowRuleProbe{policy: p.Metadata.Name, rule: r.Name, authorizer: authorizer})
	}
	return probes
}
