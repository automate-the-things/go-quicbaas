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
	"slices"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/qrdbadapter"
	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// Denial reasons securityOfficerOnlyAuthorizer records on the
// qrdbsdk.PermissionDeniedError it returns.
const (
	securityOfficerOnlyNoIdentity  = "security officer only: no identity"
	securityOfficerOnlyNotSystem   = "security officer only: identity is outside the system tenant"
	securityOfficerOnlyRoleMissing = "security officer only: identity does not hold the system Security Officer role"
)

// SecurityOfficerRoleUnresolvedError is returned when the authorizer cannot
// learn the identifiers of the system Security Officer role, so it cannot
// decide a permission reserved for that role. It is a failure to decide, not
// a denial, and the request fails closed.
type SecurityOfficerRoleUnresolvedError struct {
	// Cause is the role store's error, or nil when no role store is wired.
	Cause error
}

func (e *SecurityOfficerRoleUnresolvedError) Error() string {
	if e.Cause == nil {
		return "server: cannot resolve the system Security Officer role: no role store"
	}
	return "server: cannot resolve the system Security Officer role: " + e.Cause.Error()
}

func (e *SecurityOfficerRoleUnresolvedError) Unwrap() error { return e.Cause }

// securityOfficerOnlyAuthorizer decorates the node's authorizer so a
// permission reserved for the Security Officer (permission.SecurityOfficerOnly)
// is granted only to an identity in the system tenant that holds the system
// Security Officer role. The inner decision still runs first and its denial
// stands; this layer only narrows an allow.
//
// A role placement cannot carry the rule alone: on a standard-posture
// installation first boot seeds the system Owner with every registered
// permission, so the Owner would otherwise pass the inner check and its
// cross-tenant scope (#1656).
//
// The role is matched by identifier, resolved by name from the role store:
// qrdbsdk.SystemRoleIDs returns the derived identifier and, on a cluster
// seeded before system role identifiers moved, the legacy one still stored.
type securityOfficerOnlyAuthorizer struct {
	inner qrdbsdk.Authorizer
	// roles returns the role store to resolve the Security Officer role
	// through, or nil while none is available. It is read per call because
	// IAM comes up after the node.
	roles func() qrdbsdk.RoleNameResolver
}

// Compile-time interface check.
var _ qrdbsdk.Authorizer = (*securityOfficerOnlyAuthorizer)(nil)

// Authorize implements qrdbsdk.Authorizer.
func (a *securityOfficerOnlyAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	if err := a.inner.Authorize(ctx, identity, resource, action); err != nil {
		return err
	}
	if !permission.SecurityOfficerOnly(qrdbsdk.Permission(resource + ":" + action)) {
		return nil
	}
	return a.requireSecurityOfficer(ctx, identity, resource, action)
}

// requireSecurityOfficer returns nil when identity is a system-tenant
// identity holding the system Security Officer role.
func (a *securityOfficerOnlyAuthorizer) requireSecurityOfficer(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	deny := func(subject, reason string) error {
		return &qrdbsdk.PermissionDeniedError{Resource: resource, Action: action, Subject: subject, Reason: reason}
	}
	if identity == nil {
		return deny("", securityOfficerOnlyNoIdentity)
	}
	// IsSystemTenant also answers true for "", which names no tenant here.
	if identity.TenantID == "" || !qrdbsdk.IsSystemTenant(identity.TenantID) {
		return deny(identity.Subject, securityOfficerOnlyNotSystem)
	}
	var resolver qrdbsdk.RoleNameResolver
	if a.roles != nil {
		resolver = a.roles()
	}
	if resolver == nil {
		return &SecurityOfficerRoleUnresolvedError{}
	}
	lookupCtx := tenantctx.WithTenant(ctx, qrdbsdk.SystemTenantID)
	ids, err := qrdbsdk.SystemRoleIDs(lookupCtx, resolver, qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO)
	if err != nil {
		return &SecurityOfficerRoleUnresolvedError{Cause: err}
	}
	userID := auth.SubjectFromIdentity(identity).UserID
	if userID == 0 {
		// A token without a verified uid names no account to read, and the
		// roles it presents date from its issuance: it is refused.
		if auth.IsTokenSubject(identity) {
			return deny(identity.Subject, securityOfficerOnlyRoleMissing)
		}
		// Any other identity is a go-qrdb certificate's: the roles its
		// authenticator resolved for this request decide.
		if holdsAny(identity.Roles, ids) {
			return nil
		}
		return deny(identity.Subject, securityOfficerOnlyRoleMissing)
	}
	// A token names its account by the verified uid. The scope and the roles
	// it carries date from its issuance and never admit here: the roles the
	// account holds now, read from the same store, decide, so a revoked
	// Security Officer is refused at once.
	stored, ok := resolver.(securityOfficerStoredRoles)
	if !ok {
		return deny(identity.Subject, securityOfficerOnlyRoleMissing)
	}
	held, err := stored.storedRoleIDs(lookupCtx, qrdbsdk.SystemTenantID, userID)
	if err != nil {
		return &SecurityOfficerRoleUnresolvedError{Cause: err}
	}
	if holdsAny(held, ids) {
		return nil
	}
	return deny(identity.Subject, securityOfficerOnlyRoleMissing)
}

// holdsAny reports whether held contains any of ids.
func holdsAny(held, ids []string) bool {
	for _, id := range ids {
		if slices.Contains(held, id) {
			return true
		}
	}
	return false
}

// securityOfficerStoredRoles is the part of the role store that reads the
// role identifiers an account in tenantID holds now.
type securityOfficerStoredRoles interface {
	storedRoleIDs(ctx context.Context, tenantID string, userID uint64) ([]string, error)
}

// securityOfficerRoleStore is the identity store as the Security Officer
// check consults it: roles by name, and an account's current roles.
type securityOfficerRoleStore struct {
	*qrdbadapter.RoleAdapter
	store *iam.IdentityStore
}

// storedRoleIDs returns the roles the account holds directly and through its
// role bindings; a binding stops counting once it is removed.
func (r securityOfficerRoleStore) storedRoleIDs(ctx context.Context, tenantID string, userID uint64) ([]string, error) {
	user, err := r.store.GetUser(ctx, tenantID, userID)
	if err != nil {
		if iam.IsUserNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return iam.EffectiveRoleIDs(user), nil
}

// securityOfficerRoleResolver returns the role store the IAM components
// hold, or nil before IAM is up.
func (s *Server) securityOfficerRoleResolver() qrdbsdk.RoleNameResolver {
	if s.iamComponents == nil {
		return nil
	}
	store := s.iamComponents.GetIdentityStore()
	if store == nil {
		return nil
	}
	return securityOfficerRoleStore{RoleAdapter: qrdbadapter.WrapRole(store), store: store}
}
