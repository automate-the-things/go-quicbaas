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

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/qrdbadapter"
	"github.com/jeremyhahn/go-quicbaas/pkg/securityofficer"
)

// Denial reasons securityOfficerOnlyAuthorizer records on the
// qrdbsdk.PermissionDeniedError it returns.
const (
	securityOfficerOnlyNoIdentity  = securityofficer.ReasonNoIdentity
	securityOfficerOnlyNotSystem   = securityofficer.ReasonNotSystem
	securityOfficerOnlyRoleMissing = securityofficer.ReasonRoleMissing
)

// SecurityOfficerRoleUnresolvedError is returned when the authorizer cannot
// learn the stored system Security Officer role, so it cannot decide a
// permission reserved for that role. It is a failure to decide, not a
// denial, and the request fails closed.
type SecurityOfficerRoleUnresolvedError = securityofficer.RoleUnresolvedError

// securityOfficerOnlyAuthorizer decorates the node's authorizer so a
// permission reserved for the Security Officer (permission.SecurityOfficerOnly)
// is granted only to an identity in the system tenant that holds the system
// Security Officer role (securityofficer.Require). The inner decision still
// runs first and its denial stands; this layer only narrows an allow.
//
// A role placement cannot carry the rule alone: on a standard-posture
// installation first boot seeds the system Owner with every registered
// permission, so the Owner would otherwise pass the inner check and its
// cross-tenant scope (#1656).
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
	return (&securityofficer.Authorizer{Inner: a.inner, Roles: a.roles}).Authorize(ctx, identity, resource, action)
}

// securityOfficerRoleStore is the identity store as the Security Officer
// check consults it: roles by name, and an account's current roles.
type securityOfficerRoleStore struct {
	*qrdbadapter.RoleAdapter
	store *iam.IdentityStore
}

// Compile-time interface check.
var _ securityofficer.StoredRoles = securityOfficerRoleStore{}

// StoredRoleIDs implements securityofficer.StoredRoles.
func (r securityOfficerRoleStore) StoredRoleIDs(ctx context.Context, tenantID string, userID uint64) ([]string, error) {
	user, err := r.store.GetUser(ctx, tenantID, userID)
	if err != nil {
		if iam.IsUserNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	if user == nil {
		return nil, nil
	}
	// The roles granted through a binding in the account's own tenant count
	// as its direct roles do: an officer assigned only by binding holds the
	// role.
	return iam.EffectiveRoleIDs(user), nil
}

// securityOfficerRoleResolver returns the role store the IAM components
// hold, or nil until IAM is published. The node's listeners start before
// attachIAMComponents assigns s.iamComponents, so the field is read only
// once iamReady reports the assignment complete, as the other late-bound
// request paths read it (#3453); until then the reserved permission is
// undecidable and fails closed.
func (s *Server) securityOfficerRoleResolver() qrdbsdk.RoleNameResolver {
	if !s.iamReady.Load() || s.iamComponents == nil {
		return nil
	}
	store := s.iamComponents.GetIdentityStore()
	if store == nil {
		return nil
	}
	return securityOfficerRoleStore{RoleAdapter: qrdbadapter.WrapRole(store), store: store}
}
