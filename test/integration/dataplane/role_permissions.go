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

package dataplane

// The permissions the role tests write into the roles they create. A tenant's
// administrator writes the tenant's roles and may grant only a permission it
// holds, so each of these is one the built-in Admin role holds. Admin holds no
// entity permission (Permissions), so a role test cannot use those.
const (
	// RolePermissionRead reads one resource.
	RolePermissionRead = "secrets:read"

	// RolePermissionWrite writes one resource.
	RolePermissionWrite = "secrets:write"

	// RolePermissionDelete deletes one resource.
	RolePermissionDelete = "secrets:delete"

	// RolePermissionWildcard covers every action on the resource. A grantor
	// needs each registered permission the wildcard covers.
	RolePermissionWildcard = "secrets:*"
)

// RolePermissions lists every permission the role tests grant. The unit tier
// pins each entry to the built-in Admin role.
var RolePermissions = []string{
	RolePermissionRead,
	RolePermissionWrite,
	RolePermissionDelete,
	RolePermissionWildcard,
}
