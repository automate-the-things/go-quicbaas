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

package quicbaas

import (
	"fmt"
	"strings"
	"sync"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// PermissionScope is a permission's tenancy reach. Every permission the
// authorizer evaluates must have one: a permission without a declared scope
// is denied on every call, even to a role holding a wildcard grant.
type PermissionScope = qrdbsdk.PermissionScope

const (
	// PermissionScopeSelf acts on the caller's own tenant; members of the
	// system tenant may exercise it in every tenant.
	PermissionScopeSelf = qrdbsdk.PermissionScopeSelf

	// PermissionScopeCross acts across tenants and is exercisable only by
	// members of the system tenant.
	PermissionScopeCross = qrdbsdk.PermissionScopeCross

	// PermissionScopeTenantOnly acts only inside the caller's own tenant and
	// is denied to the system tenant.
	PermissionScopeTenantOnly = qrdbsdk.PermissionScopeTenantOnly
)

// Built-in roles a consumer may grant a declared permission to by default.
// The Security Officer role is not among them: it holds governance duties
// only, and a consumer's permission is not one.
const (
	PermissionRoleOwner    = qrdbsdk.RoleNameOwner
	PermissionRoleAdmin    = qrdbsdk.PermissionRoleAdmin
	PermissionRoleOperator = qrdbsdk.PermissionRoleOperator
	PermissionRoleUser     = qrdbsdk.PermissionRoleUser
	PermissionRoleAuditor  = qrdbsdk.PermissionRoleAuditor
)

var grantablePermissionRoles = map[string]struct{}{
	PermissionRoleOwner:    {},
	PermissionRoleAdmin:    {},
	PermissionRoleOperator: {},
	PermissionRoleUser:     {},
	PermissionRoleAuditor:  {},
}

// declaredPermissions records the scope each permission was given through
// DeclarePermissions, so a repeated identical declaration is accepted while
// a permission the platform or another layer owns is not re-declared.
var declaredPermissions = struct {
	sync.Mutex
	scopes map[Permission]PermissionScope
}{scopes: map[Permission]PermissionScope{}}

// InvalidPermissionDeclarationError is returned by DeclarePermissions when
// the declaration itself is malformed: no permissions, a permission that is
// not "resource:action", a wildcard, or a scope outside the three offered.
type InvalidPermissionDeclarationError struct {
	Permission string
	Reason     string
}

// Error implements the error interface.
func (e *InvalidPermissionDeclarationError) Error() string {
	if e.Permission == "" {
		return "invalid permission declaration: " + e.Reason
	}
	return fmt.Sprintf("invalid permission declaration %q: %s", e.Permission, e.Reason)
}

// PermissionAlreadyDeclaredError is returned by DeclarePermissions for a
// permission some other layer (go-qrdb, go-quicbaas, a module) already
// declared: its scope and grants are that layer's decision, and declaring it
// again would overwrite its scope.
type PermissionAlreadyDeclaredError struct {
	Permission Permission
}

// Error implements the error interface.
func (e *PermissionAlreadyDeclaredError) Error() string {
	return fmt.Sprintf("permission %q is already declared by the platform; a consumer declares only its own permissions", string(e.Permission))
}

// PermissionScopeConflictError is returned by DeclarePermissions when a
// permission it declared before is declared again with a different scope.
type PermissionScopeConflictError struct {
	Permission Permission
	Declared   PermissionScope
	Requested  PermissionScope
}

// Error implements the error interface.
func (e *PermissionScopeConflictError) Error() string {
	return fmt.Sprintf("permission %q is declared with scope %s; it cannot be re-declared with scope %s",
		string(e.Permission), e.Declared, e.Requested)
}

// UngrantablePermissionRoleError is returned by DeclarePermissions for a
// default role that is not one of the grantable built-in roles.
type UngrantablePermissionRoleError struct {
	Role string
}

// Error implements the error interface.
func (e *UngrantablePermissionRoleError) Error() string {
	return fmt.Sprintf("role %q cannot receive a default grant; grantable roles are %s, %s, %s, %s and %s",
		e.Role, PermissionRoleOwner, PermissionRoleAdmin, PermissionRoleOperator,
		PermissionRoleUser, PermissionRoleAuditor)
}

// DeclarePermissions adds a consumer's own permissions to the process's
// permission vocabulary: each is registered, given scope, and granted by
// default to each of defaultRoles. A declared permission is then evaluated
// by the authorizer like a built-in one — by PEP Check on every transport,
// the embedded one included — instead of being denied as undeclared.
//
// Call it once at start-up, before the server or embedded node starts, so
// the built-in roles are seeded with the default grants. It is safe for
// concurrent use and atomic: a declaration that fails validation registers
// nothing. Repeating an identical declaration is a no-op; giving a declared
// permission a different scope is refused, and so is declaring a permission
// the platform already owns.
//
// A grant to a role outside defaultRoles is made the usual way: a custom
// role listing the permission, assigned with IAM User/AssignRole.
func DeclarePermissions(scope PermissionScope, defaultRoles []string, perms ...Permission) error {
	if err := validatePermissionDeclaration(scope, defaultRoles, perms); err != nil {
		return err
	}

	declaredPermissions.Lock()
	defer declaredPermissions.Unlock()

	novel := make([]Permission, 0, len(perms))
	for _, p := range perms {
		if prev, ok := declaredPermissions.scopes[p]; ok {
			if prev != scope {
				return &PermissionScopeConflictError{Permission: p, Declared: prev, Requested: scope}
			}
			continue
		}
		if qrdbsdk.IsPermissionRegistered(p) {
			return &PermissionAlreadyDeclaredError{Permission: p}
		}
		novel = append(novel, p)
	}

	// Scope lands before the grants: a grant on a permission without a
	// scope would be denied in the window between.
	if len(novel) > 0 {
		qrdbsdk.RegisterPermissions(novel...)
		qrdbsdk.RegisterPermissionScope(scope, novel...)
		for _, p := range novel {
			declaredPermissions.scopes[p] = scope
		}
	}
	for _, r := range defaultRoles {
		qrdbsdk.RegisterPermissionRoleGrant(r, perms...)
	}
	return nil
}

// validatePermissionDeclaration checks everything DeclarePermissions can
// check without the registry, so a malformed declaration registers nothing.
func validatePermissionDeclaration(scope PermissionScope, defaultRoles []string, perms []Permission) error {
	switch scope {
	case PermissionScopeSelf, PermissionScopeCross, PermissionScopeTenantOnly:
	default:
		return &InvalidPermissionDeclarationError{Reason: fmt.Sprintf("scope %d is not self, cross or tenant-only", int(scope))}
	}
	if len(perms) == 0 {
		return &InvalidPermissionDeclarationError{Reason: "no permissions"}
	}
	for _, p := range perms {
		if p == PermissionIdentityGated {
			return &InvalidPermissionDeclarationError{Permission: string(p), Reason: "the identity-gated sentinel is not a permission"}
		}
		if strings.Contains(string(p), "*") {
			return &InvalidPermissionDeclarationError{Permission: string(p), Reason: "a wildcard is not a permission"}
		}
		if _, err := qrdbsdk.ParsePermission(string(p)); err != nil {
			return &InvalidPermissionDeclarationError{Permission: string(p), Reason: err.Error()}
		}
	}
	for _, r := range defaultRoles {
		if _, ok := grantablePermissionRoles[r]; !ok {
			return &UngrantablePermissionRoleError{Role: r}
		}
	}
	return nil
}
