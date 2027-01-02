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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/internal/identityauthz"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// qrdbPEPRBACAuthorizer implements iam.RBACAuthorizer (P6.1 of the unified
// login-plane plan) over the embedded qrdb node's RBACClient — the SAME
// single decision point every REST/gRPC/QUIC/MCP authz gate already
// consults (GetQRDBNodeClient().RBAC()) and the same store-resolved role
// grants finalizeIdentity enriches elsewhere in the stack. It is the RBAC
// half of the unified PDP: PolicyEvaluator consults it only when no ABAC
// policy explicitly allowed or denied the request.
//
// The qrdb node client is resolved per-call (not cached at construction),
// mirroring serverPermissionResolver: the node client is wired later in the
// server lifecycle than the IAM components that hold this authorizer, so a
// call before the node is ready fails closed rather than panicking on a nil
// client.
type qrdbPEPRBACAuthorizer struct {
	server *Server
	// rbac is nil in production: Authorize resolves the node's RBAC client
	// on every call. A test sets it to a double.
	rbac qrdbtransport.RBACClient
}

// newQRDBPEPRBACAuthorizer builds the RBAC fallback authorizer PEPService /
// iam.PolicyEngine.Evaluate delegates to when no ABAC policy resolves a
// request.
func newQRDBPEPRBACAuthorizer(s *Server) *qrdbPEPRBACAuthorizer {
	return &qrdbPEPRBACAuthorizer{server: s}
}

// Compile-time interface checks.
var (
	_ iam.RBACAuthorizer       = (*qrdbPEPRBACAuthorizer)(nil)
	_ identityauthz.Authorizer = (*qrdbPEPRBACAuthorizer)(nil)
)

// QRDBNodeClientUnavailableError is returned when the embedded qrdb node's
// client is not yet available (server still composing). RBAC fails closed
// on it — never silently permits.
type QRDBNodeClientUnavailableError struct{}

// Error implements the error interface.
func (e *QRDBNodeClientUnavailableError) Error() string {
	return "pep: qrdb node client is not yet available (server still composing)"
}

// Authorize projects subject into the qrdb RBACClient's Identity contract
// and delegates the decision to it — store-resolved role grants, the same
// system-tenant cross-scope rule, and the same SO deny-list every other
// qrdb-fronted authorization path observes.
func (a *qrdbPEPRBACAuthorizer) Authorize(ctx context.Context, subject *iam.Subject, resource, action string) error {
	if a.rbac != nil {
		return a.rbac.Authorize(ctx, subjectToQRDBIdentity(subject), resource, action)
	}
	node := a.server.GetQRDBNodeClient()
	if node == nil {
		return &QRDBNodeClientUnavailableError{}
	}
	identity := subjectToQRDBIdentity(subject)
	return node.RBAC().Authorize(ctx, identity, resource, action)
}

// AuthorizeIdentity implements identityauthz.Authorizer with the decision gRPC
// makes: the node's composed authorizer is asked with the identity as
// presented and, for a user identity, again with the stored user's current
// roles and attributes. Before the node exists the call is refused.
func (a *qrdbPEPRBACAuthorizer) AuthorizeIdentity(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	authz := a.server.capturedNodeAuthorizer()
	if authz == nil {
		return &QRDBNodeClientUnavailableError{}
	}
	return a.server.authorizeTokenAndStoredUser(ctx, authz, identity, resource, action)
}

// Labels AllowedBy reports in place of the policy name when the granting
// ABAC policy belongs to a tenant other than the caller's: a tenant caller
// learns that a policy it does not own granted the request, never that
// policy's or rule's name.
const (
	// systemPolicyAttribution names a grant by a system-tenant policy.
	systemPolicyAttribution = "(system tenant policy)"
	// foreignPolicyAttribution names a grant by another tenant's policy.
	foreignPolicyAttribution = "(another tenant's policy)"
)

// AllowedBy implements iam.AllowAttributor: it names the ABAC policy and
// rule that grant subject the action on resource in ctx's tenant, from the
// policy set the last ABAC sync loaded. Empty strings mean no ABAC rule
// grants it (an RBAC grant, or no sync has loaded policies yet).
//
// A caller sees the names only of its own tenant's policies; a system-tenant
// caller sees every name. The caller is the authenticated identity ctx
// carries, never subject: a PEP check names the subject it asks about, and
// that subject's tenant says nothing about who asked. A grant by a policy of
// any other tenant, the system tenant's platform-wide policies included, is
// reported as systemPolicyAttribution or foreignPolicyAttribution with no
// rule name, and so is every grant when ctx carries no authenticated
// identity bound to a tenant.
func (a *qrdbPEPRBACAuthorizer) AllowedBy(ctx context.Context, subject *iam.Subject, resource, action string) (string, string) {
	tenant, policy, rule := a.server.abacAllowAttribution.Load().grantedBy(ctx, subjectToABACIdentity(subject), resource, action)
	if policy == "" || attributionVisibleTo(ctx, tenant) {
		return policy, rule
	}
	if qrdbsdk.IsSystemTenant(tenant) {
		return systemPolicyAttribution, ""
	}
	return foreignPolicyAttribution, ""
}

// attributionVisibleTo reports whether the authenticated caller ctx carries
// may see the names of a policy that belongs to policyTenant: a system-tenant
// caller may see any, a tenant caller only its own tenant's. With no
// authenticated identity, or one bound to no tenant, it may see none.
func attributionVisibleTo(ctx context.Context, policyTenant string) bool {
	caller := qrdbsdk.IdentityFromContext(ctx)
	if caller == nil || caller.TenantID == "" {
		return false
	}
	callerTenant := qrdbsdk.NormalizeTenantID(caller.TenantID)
	if qrdbsdk.IsSystemTenant(callerTenant) {
		return true
	}
	return callerTenant == qrdbsdk.NormalizeTenantID(policyTenant)
}

// AuthorizeAttributed decides the request and names the policy behind an
// allow against one policy set: it holds the ABAC policy read lock across
// both, so an ABAC sync cannot replace the set between them.
func (a *qrdbPEPRBACAuthorizer) AuthorizeAttributed(ctx context.Context, subject *iam.Subject, resource, action string) (string, string, error) {
	a.server.abacPolicyMu.RLock()
	defer a.server.abacPolicyMu.RUnlock()
	if err := a.Authorize(ctx, subject, resource, action); err != nil {
		return "", "", err
	}
	policy, rule := a.AllowedBy(ctx, subject, resource, action)
	return policy, rule, nil
}

var _ iam.AttributedAuthorizer = (*qrdbPEPRBACAuthorizer)(nil)

// subjectToQRDBIdentity projects an iam.Subject onto the qrdb transport's
// Identity contract: ID -> Subject, TenantID (falling back to the legacy
// Tenant alias), Roles verbatim, and string-valued Attributes flattened
// into Metadata (qrdb Metadata is free-form attribute storage that does not
// influence the authorization decision itself, only audit/logging).
func subjectToQRDBIdentity(subject *iam.Subject) *qrdbtransport.Identity {
	if subject == nil {
		return &qrdbtransport.Identity{}
	}
	tenantID := subject.TenantID
	if tenantID == "" {
		tenantID = subject.Tenant
	}
	identity := &qrdbtransport.Identity{
		Subject:  subject.ID,
		TenantID: tenantID,
		Roles:    subject.Roles,
	}
	if len(subject.Attributes) > 0 {
		identity.Metadata = make(map[string]string, len(subject.Attributes))
		for k, v := range subject.Attributes {
			if s, ok := v.(string); ok {
				identity.Metadata[k] = s
			}
		}
	}
	return identity
}
