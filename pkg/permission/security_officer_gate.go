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

package permission

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// securityOfficerOnly is the set of permissions SPEC gives to the system
// tenant's Security Officer alone (docs/SPEC.md multi-tenancy row, #3156).
// Holding the permission through some other role is not enough: go-qrdb
// builds the Owner role from every registered permission, so a system Owner
// would otherwise change state every tenant shares without a Security
// Officer binding.
var securityOfficerOnly = map[qrdbsdk.Permission]struct{}{
	SharedStateWrite: {},
}

// RequiresSecurityOfficer reports whether perm is exercised only by a
// system-tenant Security Officer, whatever other role carries it.
func RequiresSecurityOfficer(perm qrdbsdk.Permission) bool {
	_, ok := securityOfficerOnly[perm]
	return ok
}

// CurrentIdentityFunc returns identity with the roles and role bindings its
// account holds now, read from the account's record rather than from what
// the caller presented. It never mutates its argument. An error refuses the
// call.
type CurrentIdentityFunc func(ctx context.Context, identity *qrdbsdk.Identity) (*qrdbsdk.Identity, error)

// SecurityOfficerGate wraps inner so a permission RequiresSecurityOfficer
// names is admitted only when inner admits it AND the identity holds the
// Security Officer role in the system tenant, through its own roles (its home
// tenant being the system tenant) or a role binding scoped to the system
// tenant. current, when not nil, supplies the roles the identity's account
// holds now, and the role check decides on them; a nil current decides on the
// identity as presented. Every other decision is inner's, unchanged. A nil
// inner is returned as nil, so a node built without a role service stays
// without an authorizer, and an already gated inner is returned as it is.
func SecurityOfficerGate(inner qrdbsdk.Authorizer, current CurrentIdentityFunc) qrdbsdk.Authorizer {
	if inner == nil {
		return nil
	}
	if g, ok := inner.(*securityOfficerGate); ok {
		return g
	}
	return &securityOfficerGate{inner: inner, current: current}
}

type securityOfficerGate struct {
	inner   qrdbsdk.Authorizer
	current CurrentIdentityFunc
}

var _ qrdbsdk.Authorizer = (*securityOfficerGate)(nil)

// Authorize implements qrdbsdk.Authorizer. inner decides first, so its
// refusals (scope, SO deny-list, ABAC) are returned as they are; the role
// check only narrows an admission, never widens a refusal. The role check
// reads the identity's current roles when the gate has a CurrentIdentityFunc,
// and an error reading them is returned as it is, refusing the call.
func (g *securityOfficerGate) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	if err := g.inner.Authorize(ctx, identity, resource, action); err != nil {
		return err
	}
	if !RequiresSecurityOfficer(qrdbsdk.Permission(resource + ":" + action)) {
		return nil
	}
	decided := identity
	if g.current != nil {
		current, err := g.current(ctx, identity)
		if err != nil {
			return err
		}
		decided = current
	}
	if HoldsSystemSecurityOfficer(decided) {
		return nil
	}
	subject := ""
	if identity != nil {
		subject = identity.Subject
	}
	return &qrdbsdk.PermissionDeniedError{
		Resource: resource,
		Action:   action,
		Subject:  subject,
		Reason:   "the system tenant's Security Officer alone holds " + resource + ":" + action,
	}
}

// HoldsSystemSecurityOfficer reports whether identity holds the Security
// Officer role in the system tenant: by the role's name or its canonical
// system role id, in its own roles when its home tenant is the system tenant,
// or in a role binding scoped to the system tenant. A nil identity, or one in
// any other tenant without such a binding, does not.
func HoldsSystemSecurityOfficer(identity *qrdbsdk.Identity) bool {
	if identity == nil {
		return false
	}
	canonical := qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO)
	isSO := func(id string) bool { return id == qrdbsdk.RoleNameSO || id == canonical }
	if identity.TenantID == qrdbsdk.SystemTenantID {
		for _, r := range identity.Roles {
			if isSO(r) {
				return true
			}
		}
	}
	for _, b := range identity.RoleBindings {
		if b.TenantID == qrdbsdk.SystemTenantID && isSO(b.RoleID) {
			return true
		}
	}
	return false
}
