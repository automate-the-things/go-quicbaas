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

// This file is the supported way for a consumer to declare its own permission
// vocabulary and default-role grants, so PEP checks that name the consumer's
// scopes are evaluated rather than refused as undeclared.
package quicbaas

import (
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	pkgpermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// PermissionDeclaration is one permission a consumer adds to the RBAC
// vocabulary: its "resource:action" name, its tenancy reach and the built-in
// roles that hold it by default. See DeclarePermissions.
type PermissionDeclaration = pkgpermission.Declaration

// InvalidPermissionDeclarationError reports a declaration DeclarePermissions
// refused; nothing in that call was registered.
type InvalidPermissionDeclarationError = pkgpermission.InvalidDeclarationError

// PermissionScope is a declared permission's tenancy reach.
type PermissionScope = qrdbsdk.PermissionScope

// The tenancy reaches a PermissionDeclaration may state.
const (
	// PermissionScopeSelf acts on the identity's own tenant; a system-tenant
	// identity may exercise it in any tenant.
	PermissionScopeSelf = qrdbsdk.PermissionScopeSelf
	// PermissionScopeCross acts across tenants and only a system-tenant
	// identity may exercise it.
	PermissionScopeCross = qrdbsdk.PermissionScopeCross
	// PermissionScopeTenantOnly is strictly tenant-local and denied to the
	// system tenant.
	PermissionScopeTenantOnly = qrdbsdk.PermissionScopeTenantOnly
)

// The built-in roles a PermissionDeclaration may grant.
const (
	PermissionRoleAdmin    = qrdbsdk.PermissionRoleAdmin
	PermissionRoleOperator = qrdbsdk.PermissionRoleOperator
	PermissionRoleUser     = qrdbsdk.PermissionRoleUser
	PermissionRoleAuditor  = qrdbsdk.PermissionRoleAuditor
)

// DeclarePermissions adds a consumer's permissions to the process-global RBAC
// vocabulary with their scopes and default built-in role grants. Call it
// before New starts the server: built-in roles are seeded and reconciled from
// the vocabulary at start. A PEP check (IAM().PEP().Check) on any transport,
// the embedded one included, then evaluates a declared permission against the
// subject's roles instead of refusing it as undeclared.
//
// It validates every declaration before registering any and answers an
// *InvalidPermissionDeclarationError for the first invalid one. Declaring a
// permission again with the same scope is a no-op; changing an existing
// permission's scope is refused.
func DeclarePermissions(decls ...PermissionDeclaration) error {
	return pkgpermission.Declare(decls...)
}
