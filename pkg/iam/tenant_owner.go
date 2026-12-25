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
	"time"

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
	return s.hasActiveOwner(ctx, tenantID, 0, false)
}

// HasActiveOwnerOtherThan reports whether tenantID has an active owner other
// than the user exclude: the check a provisioner runs after creating its own
// administrator, so the administrator it just created does not count.
func (s *IdentityStore) HasActiveOwnerOtherThan(ctx context.Context, tenantID string, exclude uint64) (bool, error) {
	return s.hasActiveOwner(ctx, tenantID, exclude, true)
}

func (s *IdentityStore) hasActiveOwner(ctx context.Context, tenantID string, exclude uint64, excluding bool) (bool, error) {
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
			if excluding && user.ID == exclude {
				continue
			}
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

// CreateFirstOwnerInvite creates a pending user and its one-time invite for a
// tenant that has no active owner yet. The system tenant may invite only a
// tenant's first owner, so the ownership check runs both before and after the
// write: a tenant that already has an active owner is refused with
// ErrTenantHasActiveOwner and nothing is written, and an owner that activates
// in between makes the call delete the new user, spend its token and refuse,
// so no second owner invite is handed out.
func (s *IdentityStore) CreateFirstOwnerInvite(ctx context.Context, tenantID string, opts CreateUserOptions,
	invites InviteStore, ttl time.Duration) (*User, string, *InviteRecord, error) {
	owned, err := s.HasActiveOwner(ctx, tenantID)
	if err != nil {
		return nil, "", nil, err
	}
	if owned {
		return nil, "", nil, ErrTenantHasActiveOwner
	}

	user, token, record, err := s.CreateInvitedUser(ctx, tenantID, opts, invites, ttl)
	if err != nil {
		return nil, "", nil, err
	}

	owned, err = s.HasActiveOwner(ctx, tenantID)
	if err == nil && !owned {
		return user, token, record, nil
	}
	cause := err
	if cause == nil {
		cause = ErrTenantHasActiveOwner
	}
	return nil, "", nil, s.rollbackInvitedUser(ctx, tenantID, user.ID, invites, token, cause)
}
