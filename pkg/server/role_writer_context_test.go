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
)

// roleWriterContext binds the caller the tests' role calls in tenantID run
// as. go-qrdb authorizes every call through the embedded client, refuses one
// with no identity or from another tenant, and lets a role's creator grant
// only permissions it holds, so the caller is an identity of tenantID holding
// the role verbs, every permission the built-in roles grant and the given
// extra ones.
func roleWriterContext(ctx context.Context, tenantID string, extra ...string) context.Context {
	perms := []string{
		string(qrdbsdk.PermissionRolesCreate), string(qrdbsdk.PermissionRolesRead),
		string(qrdbsdk.PermissionRolesUpdate), string(qrdbsdk.PermissionRolesList),
	}
	for _, r := range qrdbsdk.BuiltInRoles(tenantID) {
		for _, p := range r.Permissions {
			perms = append(perms, string(p))
		}
	}
	perms = append(perms, extra...)
	return qrdbsdk.WithIdentity(qrdbsdk.ContextWithTenant(ctx, tenantID), &qrdbsdk.Identity{
		Subject:          "role-writer",
		TenantID:         tenantID,
		ScopePermissions: perms,
	})
}
