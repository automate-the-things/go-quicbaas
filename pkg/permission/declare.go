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
	"strings"

	qrdbperm "github.com/jeremyhahn/go-qrdb/pkg/permission"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// Declaration is one permission a consumer of QuicBaaS (an application that
// embeds the broker, or one that fronts it) adds to the single qrdb RBAC
// vocabulary: the "resource:action" name, its tenancy reach, and the built-in
// roles that hold it by default.
//
// qrdb refuses a permission it has no scope for, even to a role whose grant
// would otherwise cover it, so a consumer whose PEP checks name its own scopes
// (for example "device:read") declares them here before the server starts.
type Declaration struct {
	// Permission is the "resource:action" name. Neither half may be the "*"
	// wildcard: a declaration names one concrete verb.
	Permission string

	// Scope is the permission's tenancy reach. There is no default; the
	// zero value is qrdbsdk.PermissionScopeSelf, so a declaration states the
	// reach it means.
	Scope qrdbsdk.PermissionScope

	// Roles are the built-in roles that hold the permission by default:
	// "admin", "operator", "user" and "auditor". The Security Officer role
	// is never a target: its grants are reserved for declared governance
	// duties, which a consumer declaration does not carry. Empty leaves the
	// permission reachable only through a custom role that names it.
	Roles []string
}

// InvalidDeclarationError reports a declaration Declare refused. Nothing in
// the call it came from was registered.
type InvalidDeclarationError struct {
	// Permission is the declaration's permission name as given.
	Permission string
	// Reason says why it was refused.
	Reason string
}

// Error implements the error interface.
func (e *InvalidDeclarationError) Error() string {
	return "permission: invalid declaration " + quote(e.Permission) + ": " + e.Reason
}

func quote(s string) string { return "\"" + s + "\"" }

// declarableRoles are the built-in roles a consumer declaration may place a
// permission on. The Security Officer is absent by design (see Declaration).
var declarableRoles = map[string]struct{}{
	qrdbsdk.PermissionRoleAdmin:    {},
	qrdbsdk.PermissionRoleOperator: {},
	qrdbsdk.PermissionRoleUser:     {},
	qrdbsdk.PermissionRoleAuditor:  {},
}

// Declare adds each declaration's permission to qrdb's process-global
// permission registry, records its scope, and grants it to the named built-in
// roles. It validates every declaration first and registers nothing when any
// is invalid, answering an *InvalidDeclarationError.
//
// It is idempotent: declaring a permission again with the same scope is a
// no-op apart from any new role grants. It refuses to change the scope of a
// permission that already has one, so a consumer cannot widen or narrow the
// reach of a permission qrdb, go-xkms or QuicBaaS itself declared.
//
// Call it before the server starts (before quicbaas.New or server.NewServer):
// built-in roles are seeded and reconciled from the registry at start, so a
// grant declared afterwards reaches stored roles only at the next role
// reconcile.
func Declare(decls ...Declaration) error {
	parsed := make([]qrdbsdk.Permission, len(decls))
	for i, d := range decls {
		p, err := validateDeclaration(d)
		if err != nil {
			return err
		}
		parsed[i] = p
	}
	for i, d := range decls {
		p := parsed[i]
		qrdbsdk.RegisterPermissions(p)
		qrdbsdk.RegisterPermissionScope(d.Scope, p)
		for _, role := range d.Roles {
			qrdbsdk.RegisterPermissionRoleGrant(role, p)
		}
	}
	return nil
}

// validateDeclaration checks one declaration and returns its parsed
// permission.
func validateDeclaration(d Declaration) (qrdbsdk.Permission, error) {
	refuse := func(reason string) (qrdbsdk.Permission, error) {
		return "", &InvalidDeclarationError{Permission: d.Permission, Reason: reason}
	}
	p, err := qrdbsdk.ParsePermission(d.Permission)
	if err != nil {
		return refuse(err.Error())
	}
	resource, action := qrdbsdk.PermissionResource(p), qrdbsdk.PermissionAction(p)
	if resource == "*" || action == "*" || strings.ContainsAny(d.Permission, " \t\r\n") {
		return refuse("a declaration names one concrete resource and action")
	}
	if !d.Scope.Valid() {
		return refuse("scope is not a valid permission scope")
	}
	if current, err := qrdbperm.LookupScope(p); err == nil && current != d.Scope {
		return refuse("already declared with scope " + current.String() +
			"; a declaration may not change it to " + d.Scope.String())
	}
	for _, role := range d.Roles {
		if _, ok := declarableRoles[role]; !ok {
			return refuse("role " + quote(role) +
				" is not a built-in role a declaration may grant (admin, operator, user, auditor)")
		}
	}
	return p, nil
}
