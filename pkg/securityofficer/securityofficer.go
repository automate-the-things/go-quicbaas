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

// Package securityofficer decides a permission reserved for the Security
// Officer (permission.SecurityOfficerOnly): it is granted only to an identity
// in the system tenant that holds the system Security Officer role, the role
// stored under that name. Holding the permission through any other role, the
// system Owner's every-permission grant included, does not grant it (#1656).
//
// The unified server decorates its node authorizer with Authorizer; the API
// module calls Require on every transport, so a host that mounts the module
// on its own authorizer enforces the same rule (#3453).
package securityofficer

import (
	"context"
	"errors"
	"slices"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// Denial reasons Require records on the qrdbsdk.PermissionDeniedError it
// returns.
const (
	ReasonNoIdentity  = "security officer only: no identity"
	ReasonNotSystem   = "security officer only: identity is outside the system tenant"
	ReasonRoleMissing = "security officer only: identity does not hold the system Security Officer role"
)

// RoleUnresolvedError is returned when the stored system Security Officer
// role cannot be learnt, so a permission reserved for it cannot be decided.
// It is a failure to decide, not a denial, and the request fails closed.
type RoleUnresolvedError struct {
	// Cause is the role store's error, or nil when no role store is wired.
	Cause error
}

func (e *RoleUnresolvedError) Error() string {
	if e.Cause == nil {
		return "cannot resolve the system Security Officer role: no role store"
	}
	return "cannot resolve the system Security Officer role: " + e.Cause.Error()
}

func (e *RoleUnresolvedError) Unwrap() error { return e.Cause }

// ErrNoAccountLookup is the cause of the RoleUnresolvedError Require returns
// for an identity that names an account when the role store cannot read the
// roles an account holds (it does not implement StoredRoles).
var ErrNoAccountLookup = errors.New("the role store cannot read an account's roles")

// RoleWithoutIDError reports that the role store answered the Security
// Officer's name with a role that carries no identifier.
type RoleWithoutIDError struct {
	// Name is the role name looked up.
	Name string
}

func (e *RoleWithoutIDError) Error() string {
	return "the system role " + e.Name + " is stored without an identifier"
}

// StoredRoles is the part of a role store that reads the role identifiers an
// account in tenantID holds now. Require decides an identity that names an
// account (a platform bearer, which carries the scopes its account's roles
// granted at issuance but no role identifiers) only through it: a
// RoleNameResolver that does not implement it leaves such an identity
// undecided (RoleUnresolvedError).
type StoredRoles interface {
	StoredRoleIDs(ctx context.Context, tenantID string, userID uint64) ([]string, error)
}

// Reserved reports whether resource:action is reserved for the Security
// Officer.
func Reserved(resource, action string) bool {
	return permission.SecurityOfficerOnly(qrdbsdk.Permission(resource + ":" + action))
}

// Require returns nil when identity is a system-tenant identity holding the
// system Security Officer role, as roles stores it under that name. It
// compares only that stored identifier: on a cluster seeded before system
// role identifiers moved, the identifier derived from the name may belong to
// another role, since the role store accepts caller-supplied identifiers
// (#3453). A token that names no account (auth.IsUnboundTokenSubject) is
// denied whatever roles it presents, before roles is asked. An identity that names an account is
// decided by the roles the account holds now, which roles must read through
// StoredRoles. A nil roles, a store without StoredRoles for such an
// identity, or a store that cannot answer, fails closed with
// RoleUnresolvedError; a system tenant with no Security Officer role denies.
func Require(ctx context.Context, identity *qrdbsdk.Identity, resource, action string, roles qrdbsdk.RoleNameResolver) error {
	deny := func(subject, reason string) error {
		return &qrdbsdk.PermissionDeniedError{Resource: resource, Action: action, Subject: subject, Reason: reason}
	}
	if identity == nil {
		return deny("", ReasonNoIdentity)
	}
	// IsSystemTenant also answers true for "", which names no tenant here.
	if identity.TenantID == "" || !qrdbsdk.IsSystemTenant(identity.TenantID) {
		return deny(identity.Subject, ReasonNotSystem)
	}
	if auth.IsUnboundTokenSubject(identity) {
		// A token that carried no verified uid names no account: whatever
		// role identifiers it presents, no account stands behind them. No
		// role store is needed to know that, so it is refused before one is
		// asked.
		return deny(identity.Subject, ReasonRoleMissing)
	}
	if roles == nil {
		return &RoleUnresolvedError{}
	}
	lookupCtx := tenantctx.WithTenant(ctx, qrdbsdk.SystemTenantID)
	soID, err := storedRoleID(lookupCtx, roles)
	if err != nil {
		var notFound *qrdbsdk.RoleNotFoundError
		if errors.As(err, &notFound) {
			// No Security Officer role is stored, so nobody holds it.
			return deny(identity.Subject, ReasonRoleMissing)
		}
		return &RoleUnresolvedError{Cause: err}
	}
	userID := auth.SubjectFromIdentity(identity).UserID
	if userID == 0 {
		// The identity names no account to read, so the roles its
		// authenticator resolved decide.
		if slices.Contains(identity.Roles, soID) {
			return nil
		}
		return deny(identity.Subject, ReasonRoleMissing)
	}
	// A token names its account by the verified uid. The scope and the roles
	// it carries date from its issuance and never admit here: the roles the
	// account holds now, read from the same store, decide, so a revoked
	// Security Officer is refused at once.
	stored, ok := roles.(StoredRoles)
	if !ok {
		// Nothing was looked up, so nothing is known about the account:
		// the request fails closed as undecided, not as denied.
		return &RoleUnresolvedError{Cause: ErrNoAccountLookup}
	}
	held, err := stored.StoredRoleIDs(lookupCtx, qrdbsdk.SystemTenantID, userID)
	if err != nil {
		return &RoleUnresolvedError{Cause: err}
	}
	if slices.Contains(held, soID) {
		return nil
	}
	return deny(identity.Subject, ReasonRoleMissing)
}

// storedRoleID returns the identifier the system Security Officer role is
// stored under, looked up by name.
func storedRoleID(ctx context.Context, roles qrdbsdk.RoleNameResolver) (string, error) {
	r, err := roles.GetRoleByName(ctx, qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO)
	if err != nil {
		return "", err
	}
	if r == nil || r.ID == "" {
		return "", &RoleWithoutIDError{Name: qrdbsdk.RoleNameSO}
	}
	return r.ID, nil
}

// Authorizer decorates Inner so a permission reserved for the Security
// Officer also needs Require. Inner decides first and its denial stands;
// this layer only narrows an allow.
type Authorizer struct {
	Inner qrdbsdk.Authorizer
	// Roles returns the role store to resolve the Security Officer role
	// through, or nil while none is available. It is read per call because
	// the store may come up after the authorizer.
	Roles func() qrdbsdk.RoleNameResolver
}

// Compile-time interface check.
var _ qrdbsdk.Authorizer = (*Authorizer)(nil)

// Authorize implements qrdbsdk.Authorizer.
func (a *Authorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	if err := a.Inner.Authorize(ctx, identity, resource, action); err != nil {
		return err
	}
	if !Reserved(resource, action) {
		return nil
	}
	var roles qrdbsdk.RoleNameResolver
	if a.Roles != nil {
		roles = a.Roles()
	}
	return Require(ctx, identity, resource, action, roles)
}
