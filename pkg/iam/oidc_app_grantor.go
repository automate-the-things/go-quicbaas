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

package iam

import (
	"context"
	"errors"
	"slices"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

var (
	// ErrScopeNotGrantable is the coded sentinel ScopeNotGrantableError
	// unwraps to: the caller asked to grant a permission it does not hold, or
	// to rotate the secret of an application that holds one.
	ErrScopeNotGrantable = &dberrors.QBError{
		Code: dberrors.ErrForbidden,
		Op:   "iam.app.grantor",
		Err:  &IAMMessageError{Message: "the application would hold a scope the caller does not hold"},
	}

	// ErrGrantorUnresolved is the coded sentinel GrantorUnresolvedError
	// unwraps to: the caller's permissions could not be resolved, so no
	// permission scope may be granted and no scoped application's secret
	// rotated.
	ErrGrantorUnresolved = &dberrors.QBError{
		Code: dberrors.ErrForbidden,
		Op:   "iam.app.grantor",
		Err:  &IAMMessageError{Message: "the application holds scopes but the caller's permissions cannot be resolved"},
	}

	// ErrRoutePermissionDenied is the coded sentinel
	// RoutePermissionDeniedError unwraps to.
	ErrRoutePermissionDenied = &dberrors.QBError{
		Code: dberrors.ErrForbidden,
		Op:   "iam.app.grantor",
		Err:  &IAMMessageError{Message: "the caller may not use the permission of the request"},
	}
)

// RotateSecretPermission is the permission every transport authorizes the
// rotation of an application's secret with.
const RotateSecretPermission qrdbsdk.Permission = "tenants:update"

// RoutePermissionDeniedError reports that the caller may no longer use the
// permission its request was routed with: the policies or roles changed after
// the transport asked for it. The request is refused and the application is
// unchanged.
type RoutePermissionDeniedError struct {
	// ClientID is the application the request targeted.
	ClientID string
	// Permission is the permission of the request.
	Permission qrdbsdk.Permission
	// Cause is the authorizer's denial.
	Cause error
}

// Error implements error.
func (e *RoutePermissionDeniedError) Error() string {
	msg := "iam: caller may not use " + string(e.Permission) + " for client " + e.ClientID
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns ErrRoutePermissionDenied, so the refusal is coded permission
// denied, followed by the cause when there was one.
func (e *RoutePermissionDeniedError) Unwrap() []error {
	if e.Cause == nil {
		return []error{ErrRoutePermissionDenied}
	}
	return []error{ErrRoutePermissionDenied, e.Cause}
}

// ScopeNotGrantableError reports that an application update submitted, or the
// target of a secret rotation holds, a permission scope the caller does not
// hold or a policy denies the caller. The whole request is refused and the
// application is unchanged.
type ScopeNotGrantableError struct {
	// ClientID is the application the request targeted.
	ClientID string
	// Scope is the first such permission scope the caller does not hold.
	Scope string
}

// Error implements error.
func (e *ScopeNotGrantableError) Error() string {
	return "iam: caller may not grant scope " + e.Scope + " to client " + e.ClientID
}

// Unwrap returns ErrScopeNotGrantable so callers can match the coded sentinel.
func (e *ScopeNotGrantableError) Unwrap() error {
	return ErrScopeNotGrantable
}

// GrantorUnresolvedError reports that an application update carried, or the
// target of a secret rotation holds, permission scopes but the caller's
// authority could not be resolved: no identity in the context, no qrdb RBAC
// client, an RBAC error, no authorizer, an authorizer that could not decide,
// no known deny rules for a wildcard scope, policies that kept changing during
// the decision, or, for a bearer-token caller, no user lookup, a lookup error,
// no stored user or, when the token names no user, no service application. The
// gate fails closed, so the request is refused and the application is
// unchanged.
type GrantorUnresolvedError struct {
	// ClientID is the application the request targeted.
	ClientID string
	// Reason says which part of the resolution was missing.
	Reason string
	// Cause is the RBAC, authorizer or lookup error, when there was one.
	Cause error
}

// Error implements error.
func (e *GrantorUnresolvedError) Error() string {
	msg := "iam: cannot grant scopes to client " + e.ClientID + ": " + e.Reason
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns ErrGrantorUnresolved, so the refusal is coded permission
// denied, followed by the cause when there was one.
func (e *GrantorUnresolvedError) Unwrap() []error {
	if e.Cause == nil {
		return []error{ErrGrantorUnresolved}
	}
	return []error{ErrGrantorUnresolved, e.Cause}
}

// AppManagerOption configures an AppManager.
type AppManagerOption func(*AppManager)

// GrantorUserLookup reads a stored user by tenant and user ID. The grantor
// gate uses it to resolve the current roles of a bearer-token caller, whose
// identity carries none. IdentityStore satisfies it.
type GrantorUserLookup interface {
	GetUser(ctx context.Context, tenantID string, userID uint64) (*User, error)
}

// WithGrantorUsers sets the user lookup the grantor gate resolves a
// bearer-token caller's stored roles through. Without it, an application
// update by a bearer-token caller that submits permission scopes, or its
// secret rotation for an application that holds any, is refused.
func WithGrantorUsers(users GrantorUserLookup) AppManagerOption {
	return func(m *AppManager) {
		m.grantorUsers = users
	}
}

// WithAppAuditLogger sets the audit logger a change of a client's certificates
// (its JWK Set, the address of that set or its pinned thumbprint) is recorded
// on, whichever transport carried the change.
func WithAppAuditLogger(logger AuditLogger) AppManagerOption {
	return func(m *AppManager) {
		m.auditLogger = logger
	}
}

// WithGrantorPermissions sets the qrdb RBAC resolver the grantor gate reads
// the calling identity's effective permissions from. Without it, an
// application update that submits permission scopes, or a secret rotation for
// an application that holds any, is refused.
func WithGrantorPermissions(resolver PermissionResolver) AppManagerOption {
	return func(m *AppManager) {
		m.grantor = resolver
	}
}

// WithGrantorAuthorizer sets the authorizer the grantor gate asks for every
// permission scope once the caller's permission lists cover it, so that a
// policy that denies the caller a permission counts too. resolve is called on
// each request, because the authorizer is built after IAM. Without it, or
// while it returns nil, an application update that submits permission scopes,
// or a secret rotation for an application that holds any, is refused.
func WithGrantorAuthorizer(resolve func() qrdbsdk.Authorizer) AppManagerOption {
	return func(m *AppManager) {
		m.grantorAuthorizer = resolve
	}
}

// WithGrantorDenyRules sets the deny rules the grantor gate reads to find the
// permissions nobody registered that a policy can deny under a wildcard scope.
// resolve returns the rules of the set the authorizer applies, or nil while
// they are not known. Without it, or while it returns nil, an application
// update that submits a wildcard scope, or a secret rotation for an application
// that holds one, is refused.
//
// The pointer also names the revision of the policies: resolve must return
// another one after every change of the set the authorizer applies, and must
// not return during a change. The gate reads it before and after a decision,
// and decides again when it changed.
func WithGrantorDenyRules(resolve func() *DenyRuleSet) AppManagerOption {
	return func(m *AppManager) {
		m.grantorDenyRules = resolve
	}
}

// WithGrantorDenyRuleAuthorizer sets how the grantor gate asks go-qrdb whether
// one deny rule selects the caller. build returns an authorizer that applies
// the policy it is given, and no other, to the identity as the authorizer of
// WithGrantorAuthorizer sees it, and allows everything the policy does not
// deny. The gate needs it for the rules whose effect on a wildcard scope no
// list of permissions shows (DenyRuleSet.unregistered). Without it such a rule
// refuses the scope for every caller.
func WithGrantorDenyRuleAuthorizer(build func(policy *qrdbsdk.ABACPolicy) (qrdbsdk.Authorizer, error)) AppManagerOption {
	return func(m *AppManager) {
		m.grantorDenyRuleAuthorizer = build
	}
}

// maxGrantDecisions bounds how often authorizeScopeGrant decides one request
// again because the policies changed meanwhile.
const maxGrantDecisions = 3

// scopeGrantAuthorizer returns authorizeScopeGrant for a request that was
// routed with the permission route, or with none when route is empty.
func (m *AppManager) scopeGrantAuthorizer(route qrdbsdk.Permission) appAuthorizer {
	return func(ctx context.Context, tenantID, clientID string, scopes []string) error {
		return m.authorizeScopeGrant(ctx, tenantID, clientID, route, scopes)
	}
}

// authorizeScopeGrant is the grantor gate for application updates and secret
// rotations: scopes is the submitted set for an update and the stored set for
// a rotation. Every permission scope in it, including any the application
// already holds, must be covered by the calling identity's qrdb effective
// permissions in tenantID, and the authorizer must allow the caller to use it
// (authorizeScopeUse); the first one that is not refuses the request. OIDC
// protocol scopes confer no authority and pass, as they do in
// ResolveGrantedScopes, and blanks around a scope do not count, as they do not
// there.
//
// A service token (auth.IsUnboundTokenSubject) names no user. It is bounded by
// the current scopes of its own application instead (authorizeServiceScopes);
// the RBAC list is not asked, because a service holds no roles.
//
// Any other bearer-token caller (auth.IsTokenSubject) carries no roles, so the gate
// looks the user up by the token's verified user ID in the identity's tenant
// and resolves the permissions of the user's current stored roles
// (EffectiveRoleIDs). Each wanted scope must then also be covered by the
// token's own ScopePermissions: the stored roles bound the token, and the
// token bounds the stored roles. Neither set stands in for the other.
//
// The gate fails closed: no identity, no RBAC client, an RBAC error, no
// authorizer or an authorizer error refuses any request that involves a
// permission scope, as does no user lookup, a lookup error or no stored user
// for a user's token, and no application with the client_credentials grant for
// a service token.
//
// One decision asks the authorizer several times: for route, the permission the
// transport already authorized the request with, and for the scopes. It admits
// only when the policies did not change between the first question and the
// last; otherwise the whole decision is made again, and after
// maxGrantDecisions the request is refused. One set of policies thus allows
// both the request and the scopes. A request without permission scopes has the
// transport's decision alone.
func (m *AppManager) authorizeScopeGrant(ctx context.Context, tenantID, clientID string, route qrdbsdk.Permission, scopes []string) error {
	wanted := PermissionScopes(trimScopes(scopes))
	if len(wanted) == 0 {
		return nil
	}
	for range maxGrantDecisions {
		rules := m.liveGrantorDenyRules()
		if err := m.decideScopeGrant(ctx, tenantID, clientID, route, wanted, rules); err != nil {
			return err
		}
		if m.liveGrantorDenyRules() == rules {
			return nil
		}
	}
	return &GrantorUnresolvedError{ClientID: clientID, Reason: "policies changed during the decision"}
}

// liveGrantorDenyRules returns the deny rules in force, or nil when they are
// not known.
func (m *AppManager) liveGrantorDenyRules() *DenyRuleSet {
	if m.grantorDenyRules == nil {
		return nil
	}
	return m.grantorDenyRules()
}

// decideScopeGrant makes one decision of authorizeScopeGrant, under the policy
// revision rules names.
func (m *AppManager) decideScopeGrant(ctx context.Context, tenantID, clientID string, route qrdbsdk.Permission, wanted []string, rules *DenyRuleSet) error {
	identity := grantorIdentity(ctx)
	if identity == nil {
		return &GrantorUnresolvedError{ClientID: clientID, Reason: "no caller identity"}
	}
	bearer := qrdbsdk.IdentityFromContext(ctx)
	if auth.IsUnboundTokenSubject(bearer) {
		if err := m.authorizeServiceScopes(ctx, clientID, bearer, wanted); err != nil {
			return err
		}
		return m.authorizeScopeUse(ctx, tenantID, clientID, route, wanted, rules)
	}
	if m.grantor == nil {
		return &GrantorUnresolvedError{ClientID: clientID, Reason: "no permission resolver"}
	}
	rbac := m.grantor.RBACClient()
	if rbac == nil {
		return &GrantorUnresolvedError{ClientID: clientID, Reason: "no RBAC client"}
	}

	var tokenSet map[string]struct{}
	isBearer := auth.IsTokenSubject(bearer)
	if isBearer {
		userID := auth.SubjectFromIdentity(bearer).UserID
		if m.grantorUsers == nil {
			return &GrantorUnresolvedError{ClientID: clientID, Reason: "no user lookup"}
		}
		user, err := m.grantorUsers.GetUser(ctx, bearer.TenantID, userID)
		if err != nil {
			return &GrantorUnresolvedError{ClientID: clientID, Reason: "user lookup failed", Cause: err}
		}
		if user == nil {
			return &GrantorUnresolvedError{ClientID: clientID, Reason: "no stored user"}
		}
		identity.Roles = EffectiveRoleIDs(user)
		tokenSet = verbatimSet(bearer.ScopePermissions)
	}

	held, err := listEffectivePermissions(ctx, rbac, tenantID, identity)
	if err != nil {
		return &GrantorUnresolvedError{ClientID: clientID, Reason: "permission resolution failed", Cause: err}
	}
	heldSet := verbatimSet(held)
	for _, want := range wanted {
		if !scopeCoveredByGrant(heldSet, want) {
			return &ScopeNotGrantableError{ClientID: clientID, Scope: want}
		}
		if isBearer && !scopeCoveredByGrant(tokenSet, want) {
			return &ScopeNotGrantableError{ClientID: clientID, Scope: want}
		}
	}
	return m.authorizeScopeUse(ctx, tenantID, clientID, route, wanted, rules)
}

// authorizeServiceScopes refuses unless the service the token names may pass on
// every wanted scope. A service token carries no user ID and its service holds
// no roles; what it may do is what its own application was granted. The token
// does not say which grant minted it, so the application proves it: the
// token's subject must be the client ID of an application in the token's
// tenant that may use the client_credentials grant. Each wanted scope must
// then be covered by the scopes that application holds now and by the token's
// own scopes, so a scope taken from the application no longer counts, and a
// narrow token stays narrow.
func (m *AppManager) authorizeServiceScopes(ctx context.Context, clientID string, token *qrdbsdk.Identity, wanted []string) error {
	service, err := m.storage.GetAppByTenant(ctx, token.TenantID, token.Subject)
	if err != nil {
		reason := "service application lookup failed"
		if dberrors.IsNotFound(err) {
			reason = "no service application"
		}
		return &GrantorUnresolvedError{ClientID: clientID, Reason: reason, Cause: err}
	}
	if service == nil || !slices.Contains(service.GrantTypes, GrantTypeClientCredentials) {
		return &GrantorUnresolvedError{ClientID: clientID, Reason: "no service application"}
	}
	current, carried := verbatimSet(trimScopes(service.Scopes)), verbatimSet(token.ScopePermissions)
	for _, want := range wanted {
		if !scopeCoveredByGrant(current, want) || !scopeCoveredByGrant(carried, want) {
			return &ScopeNotGrantableError{ClientID: clientID, Scope: want}
		}
	}
	return nil
}

// trimScopes returns scopes without surrounding blanks and without the empty
// ones, the names ResolveGrantedScopes issues for them.
func trimScopes(scopes []string) []string {
	out := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		if scope = strings.TrimSpace(scope); scope != "" {
			out = append(out, scope)
		}
	}
	return out
}

// verbatimSet returns scopes as the set scopeCoveredByGrant reads. Nothing is
// trimmed: the scopes of a signed token count as AuthorizedContext.HasScope
// compares them, so an entry with a blank grants nothing.
func verbatimSet(scopes []string) map[string]struct{} {
	set := make(map[string]struct{}, len(scopes))
	for _, scope := range scopes {
		set[scope] = struct{}{}
	}
	return set
}

// authorizeScopeUse asks the authorizer whether the caller may use route
// (authorizeRoute) and each wanted scope in tenantID. The permission lists
// name what roles and tokens grant; only the authorizer also applies the
// policies that deny a permission. A wildcard scope is asked as every
// registered permission it stands for, so one denied member refuses it. It
// also covers permissions that are not registered, so the authorizer is then
// asked for those that rules name (DenyRuleSet.unregistered), a rule that no
// such list answers refuses the scope for the callers it selects
// (authorizeOpenRules), and a wildcard scope with no known rules is unresolved.
//
// The authorizer gets the identity as the transport bound it, with its own
// roles and scope grants, not the copy whose roles authorizeScopeGrant
// replaced. A denial is a ScopeNotGrantableError that names the stored scope;
// any other error means the authorizer could not decide, and is a
// GrantorUnresolvedError.
func (m *AppManager) authorizeScopeUse(ctx context.Context, tenantID, clientID string, route qrdbsdk.Permission, wanted []string, rules *DenyRuleSet) error {
	var authorizer qrdbsdk.Authorizer
	if m.grantorAuthorizer != nil {
		authorizer = m.grantorAuthorizer()
	}
	if authorizer == nil {
		return &GrantorUnresolvedError{ClientID: clientID, Reason: "no authorizer"}
	}
	identity := qrdbsdk.IdentityFromContext(ctx)
	if identity == nil {
		projected := grantorIdentity(ctx)
		if projected == nil {
			return &GrantorUnresolvedError{ClientID: clientID, Reason: "no caller identity"}
		}
		identity = &qrdbsdk.Identity{
			Subject:  projected.Subject,
			TenantID: projected.TenantID,
			Roles:    projected.Roles,
			Metadata: projected.Metadata,
		}
	}
	if err := authorizeRoute(ctx, authorizer, identity, tenantID, clientID, route); err != nil {
		return err
	}
	authzCtx := qrdbsdk.ContextWithTenant(ctx, tenantID)
	registered := qrdbsdk.AllPermissions()
	for _, scope := range wanted {
		wildcard := isWildcardPermission(qrdbsdk.Permission(scope))
		if wildcard && rules == nil {
			return &GrantorUnresolvedError{ClientID: clientID, Reason: "no deny rules"}
		}
		var asked []permissionPair
		for _, name := range expandPermissionGrant(scope, registered) {
			asked = append(asked, pairOf(name))
		}
		if len(asked) == 0 {
			asked = append(asked, pairOf(scope))
		}
		if wildcard {
			pairs, open := rules.unregistered(tenantID, scope, registered)
			if err := m.authorizeOpenRules(authzCtx, identity, clientID, scope, open); err != nil {
				return err
			}
			asked = append(asked, pairs...)
		}
		for _, pair := range asked {
			err := authorizer.Authorize(authzCtx, identity, pair.resource, pair.action)
			if err == nil {
				continue
			}
			if isAuthorizerDenial(err) {
				return &ScopeNotGrantableError{ClientID: clientID, Scope: scope}
			}
			return &GrantorUnresolvedError{ClientID: clientID, Reason: "authorization failed", Cause: err}
		}
	}
	return nil
}

// authorizeRoute asks the authorizer once more for the permission the request
// was routed with, in each tenant the transport asked in: the caller's own and,
// when that is another one, the application's. An empty route asks nothing.
func authorizeRoute(ctx context.Context, authorizer qrdbsdk.Authorizer, identity *qrdbsdk.Identity, tenantID, clientID string, route qrdbsdk.Permission) error {
	if route == "" {
		return nil
	}
	tenants := []string{tenantID}
	if qrdbsdk.NormalizeTenantID(identity.TenantID) != qrdbsdk.NormalizeTenantID(tenantID) {
		tenants = append(tenants, identity.TenantID)
	}
	pair := pairOf(string(route))
	for _, tenant := range tenants {
		err := authorizer.Authorize(qrdbsdk.ContextWithTenant(ctx, tenant), identity, pair.resource, pair.action)
		if err == nil {
			continue
		}
		if isAuthorizerDenial(err) {
			return &RoutePermissionDeniedError{ClientID: clientID, Permission: route, Cause: err}
		}
		return &GrantorUnresolvedError{ClientID: clientID, Reason: "authorization failed", Cause: err}
	}
	return nil
}

// authorizeOpenRules refuses scope when one of the open deny rules selects the
// caller. go-qrdb decides that; each policy in open holds one rule, widened to
// every permission (openRulePolicy).
func (m *AppManager) authorizeOpenRules(ctx context.Context, identity *qrdbsdk.Identity, clientID, scope string, open []*qrdbsdk.ABACPolicy) error {
	pair := pairOf(scope)
	for _, policy := range open {
		if m.grantorDenyRuleAuthorizer == nil {
			return &ScopeNotGrantableError{ClientID: clientID, Scope: scope}
		}
		rule, err := m.grantorDenyRuleAuthorizer(policy)
		if err == nil && rule == nil {
			return &GrantorUnresolvedError{ClientID: clientID, Reason: "no deny rule authorizer"}
		}
		if err == nil {
			err = rule.Authorize(ctx, identity, pair.resource, pair.action)
		}
		if err == nil {
			continue
		}
		if isAuthorizerDenial(err) {
			return &ScopeNotGrantableError{ClientID: clientID, Scope: scope}
		}
		return &GrantorUnresolvedError{ClientID: clientID, Reason: "deny rule evaluation failed", Cause: err}
	}
	return nil
}

// permissionPair is a resource and an action as the authorizer is asked for
// them.
type permissionPair struct{ resource, action string }

// pairOf splits the permission name.
func pairOf(name string) permissionPair {
	p := qrdbsdk.Permission(name)
	return permissionPair{resource: qrdbsdk.PermissionResource(p), action: qrdbsdk.PermissionAction(p)}
}

// DenyRuleSet holds the deny rules of one live policy set. It names the
// permissions that a wildcard scope covers, that are not registered and that
// one of the rules can deny, so that the authorizer is asked for them too. It
// decides nothing itself. It is immutable; an empty set names nothing.
type DenyRuleSet struct {
	rules []denyRule
}

// denyRule is what one deny rule selects. Its subjects are not compared here:
// go-qrdb applies them.
type denyRule struct {
	tenant    string
	actions   []string
	resources []string
	// conditional is set for a rule with a condition that can decide two
	// permissions differently (readsPermission).
	conditional bool
	// open asks go-qrdb whether the rule selects a caller (openRulePolicy).
	open *qrdbsdk.ABACPolicy
}

// NewDenyRuleSet returns the deny rules of policies, the set the node's
// authorizer applies. Allow rules are left out.
func NewDenyRuleSet(policies []*qrdbsdk.ABACPolicy) *DenyRuleSet {
	set := &DenyRuleSet{}
	for _, policy := range policies {
		if policy == nil {
			continue
		}
		for _, rule := range policy.Spec.Rules {
			if rule.Effect == qrdbsdk.ABACEffectAllow {
				continue
			}
			set.rules = append(set.rules, denyRule{
				tenant:      policy.Metadata.Tenant,
				actions:     slices.Clone(rule.Actions),
				resources:   slices.Clone(rule.Resources),
				conditional: slices.ContainsFunc(slices.Concat(rule.When, rule.Unless), readsPermission),
				open:        openRulePolicy(policy, rule),
			})
		}
	}
	return set
}

// readsPermission reports whether condition can read more than the caller and
// the time: the resource or the action it is evaluated for, the request's
// context, or a variable of the policy, whose definition is not looked at. The
// roots of go-qrdb's policy language are subject, resource, request and time,
// so a condition that is not counted here reads the caller, the time and
// literals only. The text counts anywhere, also inside a literal. A condition
// counted without need refuses a wildcard scope to more callers; it never
// grants more.
func readsPermission(condition qrdbsdk.ABACCondition) bool {
	return slices.ContainsFunc([]string{"resource", "action", "request", "${"}, func(name string) bool {
		return strings.Contains(condition.Expression, name)
	})
}

// openRulePolicy returns a policy with the subjects of policy and, as its one
// rule, rule widened to every permission: any action, any resource, and none of
// the conditions that read them. All conditions of a rule must agree before it
// denies, so leaving some out only adds callers. A caller this policy does not
// deny is therefore one that rule denies nothing.
func openRulePolicy(policy *qrdbsdk.ABACPolicy, rule qrdbsdk.ABACRule) *qrdbsdk.ABACPolicy {
	const name = "open-deny-rule"
	tenant := policy.Metadata.Tenant
	if qrdbsdk.IsSystemTenant(tenant) {
		tenant = qrdbsdk.SystemTenantID
	}
	return &qrdbsdk.ABACPolicy{
		APIVersion: PolicyYAMLAPIVersion,
		Kind:       "Policy",
		Metadata:   qrdbsdk.ABACPolicyMetadata{Name: name, Tenant: tenant},
		Spec: qrdbsdk.ABACPolicySpec{
			Subjects:  policy.Spec.Subjects,
			Variables: policy.Spec.Variables,
			Rules: []qrdbsdk.ABACRule{{
				Name:      name,
				Effect:    qrdbsdk.ABACEffectDeny,
				Actions:   []string{"*"},
				Resources: []string{"**"},
				When:      slices.DeleteFunc(slices.Clone(rule.When), readsPermission),
				Unless:    slices.DeleteFunc(slices.Clone(rule.Unless), readsPermission),
			}},
		},
	}
}

// unregistered returns the permissions the authorizer must still be asked for
// before the wildcard scope is granted in tenantID, once it allowed every
// permission in registered that the scope covers. open holds a policy
// (openRulePolicy) for each rule that no finite list answers: one with a
// condition that can read the permission (readsPermission), or with a glob or
// variable in its resource, matches any number of permissions under the scope and need not
// decide all of them alike.
func (s *DenyRuleSet) unregistered(tenantID, scope string, registered []qrdbsdk.Permission) (pairs []permissionPair, open []*qrdbsdk.ABACPolicy) {
	tenantID = qrdbsdk.NormalizeTenantID(tenantID)
	for _, rule := range s.rules {
		// A tenant's requests meet its own policies and the system tenant's.
		// IsSystemTenant holds for a policy that names no tenant too.
		if rule.tenant != tenantID && !qrdbsdk.IsSystemTenant(rule.tenant) {
			continue
		}
		for _, action := range rule.actions {
			for _, resource := range rule.resources {
				pair, state := rule.overlap(pairOf(scope), resource, action, registered)
				switch {
				case state == overlapUnbounded && !slices.Contains(open, rule.open):
					open = append(open, rule.open)
				case state == overlapAsk && !slices.Contains(pairs, pair):
					pairs = append(pairs, pair)
				}
			}
		}
	}
	return pairs, open
}

// overlapState says what the authorizer must be asked about the permissions
// that a wildcard scope and a deny rule have in common.
type overlapState int

const (
	// overlapAnswered: there are none, or a registered one already showed how
	// the rule decides.
	overlapAnswered overlapState = iota
	// overlapAsk: one unregistered permission shows it.
	overlapAsk
	// overlapUnbounded: no single permission shows it.
	overlapUnbounded
)

// anyName stands for a resource or an action that a rule's "*" matches.
const anyName = "any"

// overlap compares scope with one resource and action of the rule, read as
// go-qrdb's policy evaluator reads them, and returns the permission to ask for
// when the state is overlapAsk.
//
// A side that the scope or the rule names is known. When both are, the overlap
// is that one permission. Otherwise it holds any number of permissions, and a
// rule whose conditions read neither side decides them alike, so one of them
// stands for all.
func (r *denyRule) overlap(scope permissionPair, ruleResource, ruleAction string, registered []qrdbsdk.Permission) (permissionPair, overlapState) {
	pair := scope
	prefix, actionPattern := strings.CutSuffix(ruleAction, "*")
	anyAction := false
	switch {
	case scope.action == "*":
		pair.action, anyAction = ruleAction, actionPattern
	case ruleAction != scope.action && (!actionPattern || !strings.HasPrefix(scope.action, prefix)):
		return pair, overlapAnswered
	}
	resourcePattern := isResourcePattern(ruleResource)
	literal := strings.Trim(ruleResource, "/")
	anyResource := false
	switch {
	case scope.resource == "*":
		pair.resource, anyResource = literal, resourcePattern
	case !resourcePattern && literal != scope.resource:
		return pair, overlapAnswered
	}

	if !anyAction && !anyResource {
		if isRegisteredPair(registered, pair) {
			return pair, overlapAnswered
		}
		return pair, overlapAsk
	}
	if r.conditional || (anyResource && literal != "*" && literal != "**") {
		return pair, overlapUnbounded
	}
	if slices.ContainsFunc(registered, func(p qrdbsdk.Permission) bool {
		if isWildcardPermission(p) {
			return false
		}
		known := pairOf(string(p))
		return (known.action == pair.action || (anyAction && strings.HasPrefix(known.action, prefix))) &&
			(known.resource == pair.resource || (anyResource && !strings.Contains(known.resource, "/")))
	}) {
		return pair, overlapAnswered
	}
	if anyAction {
		pair.action = prefix + anyName
	}
	if anyResource {
		pair.resource = anyName
	}
	return pair, overlapAsk
}

// isResourcePattern reports whether a policy resource can match more than one
// resource: it has a glob, or a variable written ${name}, {name} or, as a
// whole path segment, :name.
func isResourcePattern(resource string) bool {
	if strings.ContainsAny(resource, "*{") {
		return true
	}
	for segment := range strings.SplitSeq(resource, "/") {
		if len(segment) > 1 && segment[0] == ':' {
			return true
		}
	}
	return false
}

// isRegisteredPair reports whether registered holds the concrete permission
// pair.
func isRegisteredPair(registered []qrdbsdk.Permission, pair permissionPair) bool {
	return slices.ContainsFunc(registered, func(p qrdbsdk.Permission) bool {
		return !isWildcardPermission(p) && pairOf(string(p)) == pair
	})
}

// isAuthorizerDenial reports whether err is the authorizer's decision to deny,
// by role or by policy, and not its failure to decide.
func isAuthorizerDenial(err error) bool {
	var roleDenied *qrdbsdk.PermissionDeniedError
	var policyDenied *qrdbsdk.ABACPolicyDeniedError
	return errors.As(err, &roleDenied) || errors.As(err, &policyDenied)
}

// grantorIdentity returns the calling identity as qrdb's RBAC sees it: the
// verified qrdb identity when the transport bound one, otherwise the
// authenticated quicbaas Subject the transport projected (the same
// projection the server's PEP authorizer hands qrdb). It returns nil when the
// context carries neither. The result is a copy: the Roles it carries are the
// identity's own, which are empty for a bearer-token caller, and
// authorizeScopeGrant replaces them with that caller's stored roles.
func grantorIdentity(ctx context.Context) *qrdbtransport.Identity {
	if identity := qrdbsdk.IdentityFromContext(ctx); identity != nil && identity.Subject != "" {
		return &qrdbtransport.Identity{
			Subject:  identity.Subject,
			TenantID: identity.TenantID,
			Roles:    identity.Roles,
			Metadata: identity.Metadata,
		}
	}
	subject, bound := auth.SubjectFromContext(ctx)
	if !bound || !subject.Authenticated || subject.ID == "" {
		return nil
	}
	return &qrdbtransport.Identity{
		Subject:  subject.ID,
		TenantID: subject.TenantID,
		Roles:    subject.Roles,
	}
}
