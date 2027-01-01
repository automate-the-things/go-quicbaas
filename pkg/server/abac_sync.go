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
	"errors"
	"math"
	"slices"
	"sort"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// qrdbABACSync implements iam.ABACSync (P6.1 end-state of the unified
// login-plane plan) by recomputing the FULL cross-tenant policy set from
// storage and pushing it into the embedded qrdb node's live ABAC decorator
// via Node.ABACPolicyReloader(). It is the seam iam.PolicyEngine drives
// after every policy CRUD mutation, and once at startup
// (initABACPolicies), so qrdb stays the single authorization decision
// point instead of pkg/iam caching a stale duplicate compiled
// representation.
type qrdbABACSync struct {
	server        *Server
	tenantManager iam.TenantManager
	storage       iam.PolicyStorage
	// enforced are the converted policies that the last successful load
	// enforced for each tenant, and no stand-in. The server's abacPolicyMu
	// guards it.
	enforced map[string][]*qrdbsdk.ABACPolicy
}

// newQRDBABACSync builds the ABACSync the composed PolicyEngine drives.
func newQRDBABACSync(s *Server, tenantManager iam.TenantManager, storage iam.PolicyStorage) *qrdbABACSync {
	return &qrdbABACSync{server: s, tenantManager: tenantManager, storage: storage}
}

// Compile-time interface check.
var _ iam.ABACSync = (*qrdbABACSync)(nil)

// Sync lists every tenant's policies (plus the system tenant's
// platform-wide policies), converts them to qrdb's abac.Policy wire shape,
// and atomically reloads the node's live ABAC decorator. Reload is
// all-or-nothing on the qrdb side: an invalid policy set is rejected and
// leaves the previously active set fully in force. A tenant whose barrier is
// sealed does not fail the reload: its unreadable policies are replaced by
// sealedTenantDenyPolicy until it is unsealed. Neither does a tenant whose
// DELETE has started: its stored policies hold until it is gone, and when they
// cannot be loaded, those that the last load enforced for it, or a stand-in
// (deletingTenantPolicies.standIn). One deleting tenant's policies never
// change what holds in another.
func (a *qrdbABACSync) Sync(ctx context.Context) error {
	node := a.server.getQRDBNode()
	if node == nil {
		return &QRDBNodeClientUnavailableError{}
	}
	reloader := node.ABACPolicyReloader()
	if reloader == nil {
		// The node was constructed without WithABACLiveReload and has no
		// policies to reload into -- nothing to do (matches qrdb's own
		// zero-overhead-when-unconfigured contract).
		return nil
	}

	live, sealed, deleting, err := a.allPolicies(ctx)
	if err != nil {
		return err
	}

	var logger iamStorageLogger
	if a.server.logger != nil {
		logger = a.server.logger
	}
	load := &abacLoad{reload: reloader.Reload, logger: logger, own: make(map[string][]*qrdbsdk.ABACPolicy, len(live)+len(deleting))}
	for _, t := range live {
		converted, err := policiesToABAC(t.policies, logger)
		if err != nil {
			return err
		}
		load.own[t.tenantID] = converted
		load.others = append(load.others, converted...)
	}
	for _, tenantID := range sealed {
		if logger != nil {
			logger.Warnf("abac sync: tenant %q is sealed, its stored policies are not loaded: every request in it except its barrier's is denied until it is unsealed", tenantID)
		}
		load.others = append(load.others, sealedTenantDenyPolicy(tenantID))
	}
	for i := range deleting {
		d := &deleting[i]
		d.emptied = a.tenantEmptied(ctx, d.tenantID, logger)
		if d.err == nil {
			d.converted, d.err = policiesToABAC(d.policies, logger)
		}
	}

	// The live set and its attribution are published together: a PEP
	// decision and its attribution (AuthorizeAttributed) hold the read lock,
	// so neither sees one set's decision with another set's attribution, nor
	// a set that is loaded only to try a deleting tenant's policies.
	a.server.abacPolicyMu.Lock()
	defer a.server.abacPolicyMu.Unlock()
	for i := range deleting {
		load.deleting = append(load.deleting, deleting[i].choices(a.enforced))
	}
	set, err := load.run()
	if err != nil {
		return err
	}
	a.server.abacAllowAttribution.Store(newABACAllowAttribution(set))
	a.enforced = load.own
	return nil
}

// tenantEmptied reports whether the DELETE of tenantID has emptied the
// tenant's own store. What cannot be read counts as not emptied, which denies
// more.
func (a *qrdbABACSync) tenantEmptied(ctx context.Context, tenantID string, logger iamStorageLogger) bool {
	reader, ok := a.tenantManager.(iam.TenantEmptiedReader)
	if !ok {
		return false
	}
	emptied, err := reader.TenantEmptied(tenantctx.WithSystem(ctx), tenantID)
	if err != nil {
		if logger != nil {
			logger.Warnf("abac sync: cannot read how far the deletion of tenant %q is, its store counts as not emptied: %v", tenantID, err)
		}
		return false
	}
	return emptied
}

// abacChoice is one set of policies that can hold in a deleting tenant.
type abacChoice struct {
	policies []*qrdbsdk.ABACPolicy
	// standIn is set when they are not the tenant's own.
	standIn bool
}

// abacTenantChoices are the choices for one deleting tenant, the best first.
type abacTenantChoices struct {
	tenantID string
	choices  []abacChoice
}

// choices returns what can hold in the deleting tenant: its stored policies,
// those that the last load enforced, and the stand-in.
func (d *deletingTenantPolicies) choices(enforced map[string][]*qrdbsdk.ABACPolicy) abacTenantChoices {
	c := abacTenantChoices{tenantID: d.tenantID}
	if d.err == nil {
		c.choices = append(c.choices, abacChoice{policies: d.converted})
	}
	// An entry without a policy is a tenant that is known to have had none.
	if last, ok := enforced[d.tenantID]; ok {
		c.choices = append(c.choices, abacChoice{policies: last})
	}
	c.choices = append(c.choices, abacChoice{policies: []*qrdbsdk.ABACPolicy{d.standIn()}, standIn: true})
	return c
}

// standIn returns the policy for a deleting tenant of which no policies can be
// loaded and none are remembered. Nothing of an emptied tenant is left to
// protect, and its DELETE must be repeatable. Any other may hold denies.
func (d *deletingTenantPolicies) standIn() *qrdbsdk.ABACPolicy {
	switch {
	case d.emptied:
		return deletingTenantDenyPolicy(d.tenantID)
	case abacTenantSealed(d.err):
		return sealedTenantDenyPolicy(d.tenantID)
	}
	return unloadedTenantDenyPolicy(d.tenantID)
}

// abacLoad is one load of the policy set. The caller holds abacPolicyMu. A
// refused reload leaves the set in force that was there before it.
type abacLoad struct {
	reload func([]*qrdbsdk.ABACPolicy) error
	logger iamStorageLogger
	// others are the policies of every tenant that is not being deleted.
	others   []*qrdbsdk.ABACPolicy
	deleting []abacTenantChoices
	// own are the tenants' own policies that the load enforced.
	own map[string][]*qrdbsdk.ABACPolicy
}

// run loads the set and returns what is in force. First every deleting tenant
// gets its best choice. When the engine refuses that set, each of them is
// denied everything, and gets the best choice that the engine takes, one
// tenant after the other. When the engine refuses the set with the denies too,
// the fault is not in a deleting tenant: run fails, and nothing has changed.
func (l *abacLoad) run() ([]*qrdbsdk.ABACPolicy, error) {
	chosen := make([]abacChoice, len(l.deleting))
	for i, d := range l.deleting {
		chosen[i] = d.choices[0]
	}
	set := l.set(chosen)
	if err := l.reload(set); err != nil {
		if len(l.deleting) == 0 {
			return nil, err
		}
		if l.logger != nil {
			l.logger.Warnf("abac sync: the policy set was refused, the policies of the tenants being deleted are tried one tenant at a time: %v", err)
		}
		for i, d := range l.deleting {
			chosen[i] = abacChoice{policies: []*qrdbsdk.ABACPolicy{unloadedTenantDenyPolicy(d.tenantID)}, standIn: true}
		}
		set = l.set(chosen)
		if err := l.reload(set); err != nil {
			return nil, err
		}
		for i := range l.deleting {
			set = l.decide(chosen, i, set)
		}
	}
	for i, d := range l.deleting {
		if !chosen[i].standIn {
			l.own[d.tenantID] = chosen[i].policies
		} else if l.logger != nil {
			l.logger.Warnf("abac sync: tenant %q is being deleted and its stored policies are not loaded: the policy %q stands in for them", d.tenantID, chosen[i].policies[0].Metadata.Name)
		}
	}
	return set, nil
}

// decide gives the deleting tenant i the first of its choices that loads, and
// returns the set that is then in force. When none loads, inForce stays, which
// denies everything in the tenant.
func (l *abacLoad) decide(chosen []abacChoice, i int, inForce []*qrdbsdk.ABACPolicy) []*qrdbsdk.ABACPolicy {
	denied := chosen[i]
	for _, choice := range l.deleting[i].choices {
		chosen[i] = choice
		set := l.set(chosen)
		err := l.reload(set)
		if err == nil {
			return set
		}
		if l.logger != nil {
			l.logger.Warnf("abac sync: policies of tenant %q, which is being deleted, were refused: %v", l.deleting[i].tenantID, err)
		}
	}
	chosen[i] = denied
	return inForce
}

// set is the whole policy set with the chosen policies of the deleting tenants.
func (l *abacLoad) set(chosen []abacChoice) []*qrdbsdk.ABACPolicy {
	set := slices.Clone(l.others)
	for _, c := range chosen {
		set = append(set, c.policies...)
	}
	return set
}

// policiesToABAC converts the stored policies for qrdb's ABAC engine. A
// flagged entry (a stored record that did not decode strictly) is never
// converted: none of its rules take effect, so what it would have allowed
// is denied. Each one is logged at WARN with its name and unknown keys.
func policiesToABAC(policies []*iam.Policy, logger iamStorageLogger) ([]*qrdbsdk.ABACPolicy, error) {
	converted := make([]*qrdbsdk.ABACPolicy, 0, len(policies))
	for _, p := range policies {
		if p.LoadError != nil {
			if logger != nil {
				logger.Warnf("abac sync: stored policy not applied, every request in its tenant is denied until it is repaired or deleted: tenant=%q name=%q unknown_keys=%q reason=%q",
					p.LoadError.TenantID, p.LoadError.Name, strings.Join(p.LoadError.UnknownKeys, ","), p.LoadError.Reason)
			}
			converted = append(converted, flaggedRecordDenyPolicy(p))
			continue
		}
		abacPolicy, err := policyToABAC(p)
		if err != nil {
			return nil, err
		}
		converted = append(converted, abacPolicy)
	}
	return converted, nil
}

// flaggedRecordDenyRule names the rule of the policy that stands in for a
// stored record that did not decode strictly.
const flaggedRecordDenyRule = "stored-record-not-applied"

// flaggedRecordDenyPolicy returns the policy that stands in for a stored
// record that did not decode strictly. Its rules are unknown, so it may have
// held denies: skipping it could let another allow policy or the RBAC
// fallback admit a request it blocked. It therefore denies every request in
// the record's tenant (its storage key names the tenant even when its body
// does not decode). A record whose tenant is unknown is scoped to the system
// tenant, whose policies apply to every tenant, so it denies everywhere.
func flaggedRecordDenyPolicy(p *iam.Policy) *qrdbsdk.ABACPolicy {
	tenant := p.LoadError.TenantID
	if tenant == "" {
		tenant = qrdbsdk.SystemTenantID
	}
	return &qrdbsdk.ABACPolicy{
		APIVersion: iam.PolicyYAMLAPIVersion,
		Kind:       "Policy",
		Metadata: qrdbsdk.ABACPolicyMetadata{
			Name:   p.LoadError.Name,
			Tenant: tenant,
		},
		Spec: qrdbsdk.ABACPolicySpec{
			Subjects: qrdbsdk.ABACSubjectSelector{Any: true},
			Rules: []qrdbsdk.ABACRule{{
				Name:      flaggedRecordDenyRule,
				Effect:    qrdbsdk.ABACEffectDeny,
				Actions:   []string{"*"},
				Resources: []string{"**"},
			}},
		},
	}
}

// allPolicies enumerates every tenant (via TenantManager) plus the system
// tenant and lists each one's stored policies. PolicyStorage only supports
// per-tenant listing, so a global scan is composed here rather than in
// pkg/iam, which must not depend on qrdb's cross-tenant tenant.SystemTenantID
// concept. Storage routes by the context's tenant, so the catalog is read in
// the system namespace and each tenant's policies under that tenant's own
// context, whatever tenant the triggering request was bound to.
//
// A tenant whose barrier is sealed cannot be listed; it is returned in sealed
// instead of failing the scan, so one sealed tenant does not stop every other
// tenant's reload. A tenant whose creation has not finished is skipped: nobody
// can use it. A tenant whose DELETE has started is returned in deleting, with
// its policies or why they could not be read, since its removal may have taken
// its store already. The system tenant is never skipped: its policies apply to
// every tenant, so a failure to read them still fails the scan.
func (a *qrdbABACSync) allPolicies(ctx context.Context) (live []tenantPolicies, sealed []string, deleting []deletingTenantPolicies, err error) {
	tenantIDs := map[string]struct{}{qrdbsdk.SystemTenantID: {}}

	sysCtx := tenantctx.WithSystem(ctx)
	if a.tenantManager != nil {
		tenants, err := a.tenantManager.ListTenants(sysCtx, iam.ListOptions{})
		if err != nil {
			return nil, nil, nil, err
		}
		for _, t := range tenants {
			tenantIDs[t.ID] = struct{}{}
			if t.Provisioning == nil || t.ID == qrdbsdk.SystemTenantID {
				continue
			}
			delete(tenantIDs, t.ID)
			if t.Provisioning.State == iam.TenantProvisioningDeleting {
				d := deletingTenantPolicies{tenantPolicies: tenantPolicies{tenantID: t.ID}}
				d.policies, d.err = a.storage.ListPolicies(tenantctx.WithTenant(ctx, t.ID), t.ID, iam.ListOptions{})
				deleting = append(deleting, d)
			}
		}
	}

	for tenantID := range tenantIDs {
		policies, err := a.storage.ListPolicies(tenantctx.WithTenant(ctx, tenantID), tenantID, iam.ListOptions{})
		if err != nil {
			if tenantID != qrdbsdk.SystemTenantID && abacTenantSealed(err) {
				sealed = append(sealed, tenantID)
				continue
			}
			return nil, nil, nil, err
		}
		live = append(live, tenantPolicies{tenantID: tenantID, policies: policies})
	}
	sort.Strings(sealed)
	return live, sealed, deleting, nil
}

// tenantPolicies are the stored policies of a tenant.
type tenantPolicies struct {
	tenantID string
	policies []*iam.Policy
}

// deletingTenantPolicies are the stored policies of a tenant whose DELETE has
// started, and converted, or err, which says why they could not be read or
// converted.
type deletingTenantPolicies struct {
	tenantPolicies
	converted []*qrdbsdk.ABACPolicy
	err       error
	// emptied is set once the DELETE has emptied the tenant's own store.
	emptied bool
}

// abacTenantSealed reports whether err says a tenant's own store cannot be
// opened because its barrier is sealed (or not open on this node).
func abacTenantSealed(err error) bool {
	return errors.Is(err, qrdbsdk.ErrTenantStoreSealed) || errors.Is(err, qrdbsdk.ErrTenantSealed)
}

const (
	// sealedTenantDenyPolicyName names the policy that stands in for a
	// sealed tenant's unreadable policies.
	sealedTenantDenyPolicyName = "tenant-sealed"
	// sealedTenantDenyRule names its one rule.
	sealedTenantDenyRule = "tenant-sealed-policies-not-loaded"
	// sealedTenantBarrierResource is the permission resource of the tenant
	// barrier routes (status, unseal), the one thing a sealed tenant must
	// still be able to reach.
	sealedTenantBarrierResource = "tenant_barrier"
)

// sealedTenantDenyPolicy returns the policy that stands in for a sealed
// tenant's stored policies. They cannot be read, so they may hold denies:
// leaving the tenant with no policy could let the RBAC fallback or a
// platform-wide allow admit a request one of them blocked. It therefore
// denies every request in that tenant except those on the tenant's barrier,
// which stay decided by the platform-wide policies and RBAC so the tenant
// can still be unsealed. The next reload after the unseal replaces it with
// the tenant's stored policies.
func sealedTenantDenyPolicy(tenantID string) *qrdbsdk.ABACPolicy {
	return &qrdbsdk.ABACPolicy{
		APIVersion: iam.PolicyYAMLAPIVersion,
		Kind:       "Policy",
		Metadata: qrdbsdk.ABACPolicyMetadata{
			Name:   sealedTenantDenyPolicyName,
			Tenant: tenantID,
		},
		Spec: qrdbsdk.ABACPolicySpec{
			Subjects: qrdbsdk.ABACSubjectSelector{Any: true},
			Rules: []qrdbsdk.ABACRule{{
				Name:      sealedTenantDenyRule,
				Effect:    qrdbsdk.ABACEffectDeny,
				Actions:   []string{"*"},
				Resources: []string{"**"},
				Unless:    []qrdbsdk.ABACCondition{{Expression: "resource == '" + sealedTenantBarrierResource + "'"}},
			}},
		},
	}
}

const (
	// deletingTenantDenyPolicyName names the policy that stands in for the
	// policies of a tenant being deleted when they cannot be loaded.
	deletingTenantDenyPolicyName = "tenant-deleting"
	// deletingTenantDenyRule names its rule for every resource but the
	// tenant barrier and the one the tenant DELETE route asks.
	deletingTenantDenyRule = "tenant-deleting-policies-not-loaded"
	// deletingTenantActionsDenyRule names its rule for the other actions on
	// the resource that the tenant DELETE route asks.
	deletingTenantActionsDenyRule = "tenant-deleting-only-delete"
	// tenantDeleteResource and tenantDeleteAction are the permission that
	// the tenant DELETE route asks.
	tenantDeleteResource = "tenants"
	tenantDeleteAction   = "delete"
)

const (
	// unloadedTenantDenyPolicyName names the policy that stands in for a
	// deleting tenant's policies when nothing is known about them.
	unloadedTenantDenyPolicyName = "tenant-policies-unknown"
	// unloadedTenantDenyRule names its one rule.
	unloadedTenantDenyRule = "tenant-policies-unknown-all-denied"
)

// unloadedTenantDenyPolicy denies every request in the tenant, without any
// exemption: its unknown policies may deny whatever an exemption would open.
func unloadedTenantDenyPolicy(tenantID string) *qrdbsdk.ABACPolicy {
	p := sealedTenantDenyPolicy(tenantID)
	p.Metadata.Name = unloadedTenantDenyPolicyName
	p.Spec.Rules[0].Name = unloadedTenantDenyRule
	p.Spec.Rules[0].Unless = nil
	return p
}

// deletingTenantDenyPolicy returns the policy that stands in for the stored
// policies of a tenant whose DELETE has emptied its store, when they cannot be
// loaded. It denies every request in that tenant except those on its barrier
// and the tenant DELETE's permission, which stay decided by the platform-wide
// policies and RBAC, so that the DELETE can be repeated until the tenant is
// gone.
func deletingTenantDenyPolicy(tenantID string) *qrdbsdk.ABACPolicy {
	p := sealedTenantDenyPolicy(tenantID)
	p.Metadata.Name = deletingTenantDenyPolicyName
	rule := &p.Spec.Rules[0]
	rule.Name = deletingTenantDenyRule
	// One true condition is enough to exempt a request.
	rule.Unless = append(rule.Unless, qrdbsdk.ABACCondition{Expression: "resource == '" + tenantDeleteResource + "'"})
	p.Spec.Rules = append(p.Spec.Rules, qrdbsdk.ABACRule{
		Name:      deletingTenantActionsDenyRule,
		Effect:    qrdbsdk.ABACEffectDeny,
		Actions:   actionsExcept(tenantDeleteAction),
		Resources: []string{tenantDeleteResource},
	})
	return p
}

// actionsExcept returns rule actions that match every action but the given
// one. A condition cannot read the action, and a rule's actions match only
// whole or by prefix ("read*"), so the list holds each shorter beginning of the
// action, each beginning that departs from it, and each longer action.
func actionsExcept(action string) []string {
	var actions []string
	for i := 0; i <= len(action); i++ {
		if i < len(action) {
			actions = append(actions, action[:i])
		}
		for b := 0; b <= math.MaxUint8; b++ {
			if i < len(action) && action[i] == byte(b) {
				continue
			}
			actions = append(actions, action[:i]+string([]byte{byte(b)})+"*")
		}
	}
	return actions
}

// resyncABACOnTenantUnseal reloads the live policy set each time a tenant's
// barrier opens, so the tenant's stored policies replace its sealed stand-in.
func (s *Server) resyncABACOnTenantUnseal(sync func(context.Context) error) {
	s.tenantUnsealHooks.Register(tenantUnsealFunc(func(ctx context.Context, tenantID string) {
		if err := sync(ctx); err != nil && s.logger != nil {
			s.logger.WithError(err).Warnf("ABAC policy sync after tenant %s was unsealed failed; its stored policies are not enforced yet", tenantID)
		}
	}))
}

// policyToABAC converts an iam.Policy to qrdb's abac.Policy wire shape
// (qrdbsdk.ABACPolicy). The two schemas are structurally identical by
// construction (qrdb's ABAC engine was ported from this package's own
// evaluator/compiler/trie, since deleted in favor of this live seam), so
// the conversion is a faithful, lossless field-by-field copy: every
// operator, condition expression, and resource-pattern syntax quicbaas's
// policy documents use is understood verbatim by qrdb's condition parser
// and resource trie. The one exception is a nested And/Or/Not condition,
// which qrdb cannot hold; it is refused (see conditionsToABAC).
func policyToABAC(p *iam.Policy) (*qrdbsdk.ABACPolicy, error) {
	if p == nil {
		return nil, nil
	}
	rules := make([]qrdbsdk.ABACRule, 0, len(p.Spec.Rules))
	for _, r := range p.Spec.Rules {
		when, err := conditionsToABAC("when", r.When)
		if err != nil {
			return nil, err
		}
		unless, err := conditionsToABAC("unless", r.Unless)
		if err != nil {
			return nil, err
		}
		rules = append(rules, qrdbsdk.ABACRule{
			Name:      r.Name,
			Effect:    qrdbsdk.ABACEffect(r.Effect),
			Priority:  r.Priority,
			Actions:   r.Actions,
			Resources: r.Resources,
			When:      when,
			Unless:    unless,
		})
	}
	return &qrdbsdk.ABACPolicy{
		APIVersion: p.APIVersion,
		Kind:       p.Kind,
		Metadata: qrdbsdk.ABACPolicyMetadata{
			Name:        p.Metadata.Name,
			Tenant:      p.Metadata.Tenant,
			Description: p.Metadata.Description,
			Labels:      p.Metadata.Labels,
			Priority:    p.Metadata.Priority,
			Created:     p.Metadata.Created,
			Updated:     p.Metadata.Updated,
		},
		Spec: qrdbsdk.ABACPolicySpec{
			Subjects: qrdbsdk.ABACSubjectSelector{
				Users:         p.Spec.Subjects.Users,
				Groups:        p.Spec.Subjects.Groups,
				Roles:         p.Spec.Subjects.Roles,
				Services:      p.Spec.Subjects.Services,
				Match:         p.Spec.Subjects.Match,
				Authenticated: p.Spec.Subjects.Authenticated,
				Any:           p.Spec.Subjects.Any,
			},
			Variables: p.Spec.Variables,
			Rules:     rules,
		},
	}, nil
}

// conditionsToABAC converts iam.Condition to qrdb's flat Expression-string
// ABAC condition DSL. iam.Condition also carries And/Or/Not sub-condition
// fields that qrdb's condition cannot hold; a condition using them is
// refused with iam.ErrConditionNested rather than dropped, because dropping
// an authorization condition would widen what the rule matches. Writes are
// already refused by iam.Rule.Validate; this check is defence in depth for
// policies stored before that validation existed. Boolean composition
// ("a and b", "a or b", "not a") is written textually WITHIN a single
// Expression string, using a parser grammar identical in both engines (verified
// operator-for-operator: ==, !=, eq, neq, >=, <=, >, <, between, endswith,
// startswith, contains, matches, like, in, notin, containsall, containsany,
// notcontains, overlaps, disjoint, exists, notexists).
func conditionsToABAC(field string, conds []iam.Condition) ([]qrdbsdk.ABACCondition, error) {
	if err := iam.ValidateConditions(field, conds); err != nil {
		return nil, err
	}
	if len(conds) == 0 {
		return nil, nil
	}
	out := make([]qrdbsdk.ABACCondition, 0, len(conds))
	for _, c := range conds {
		out = append(out, qrdbsdk.ABACCondition{Expression: c.Expression})
	}
	return out, nil
}
