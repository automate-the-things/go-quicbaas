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

package iam

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// tenantOwnerPageSize is how many users HasActiveOwner reads per page.
const tenantOwnerPageSize = 100

// IsTenantOwnerRole reports whether a role makes its holder the tenant's
// owner: the tenant's built-in administrator role, under either of the
// names it carries (tenant_admin, and the built-in Admin role a
// self-registrant and an accepted owner invite are bound to).
func IsTenantOwnerRole(role *Role) bool {
	if role == nil {
		return false
	}
	return role.Name == string(AdminRoleTenantAdmin) || role.Name == qrdbsdk.RoleNameAdmin
}

// HasActiveOwner reports whether tenantID has an active owner: at least
// one enabled user, one whose lifecycle lets it authenticate, holding the
// tenant's administrator role. A pending invitee is not an owner until it
// activates. It is the production tenantctx.OwnerProbe.
func (s *IdentityStore) HasActiveOwner(ctx context.Context, tenantID string) (bool, error) {
	if err := validateTenantID(tenantID); err != nil {
		return false, err
	}
	ctx = tenantctx.WithTenant(ctx, tenantID)
	for offset := 0; ; offset += tenantOwnerPageSize {
		users, err := s.ListUsers(ctx, tenantID, ListOptions{Limit: tenantOwnerPageSize, Offset: offset})
		if err != nil {
			return false, err
		}
		for _, user := range users {
			if !user.CanAuthenticate() {
				continue
			}
			roles, err := s.GetUserRoles(ctx, tenantID, user.ID)
			if err != nil {
				return false, err
			}
			for _, role := range roles {
				if IsTenantOwnerRole(role) {
					return true, nil
				}
			}
		}
		if len(users) < tenantOwnerPageSize {
			return false, nil
		}
	}
}
