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
	"math"
	"slices"
	"strings"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// tenantOwnerListLimit is the window HasActiveOwner lists: one page that holds
// every user of the tenant, so the backend answers from one read of the
// tenant's membership.
const tenantOwnerListLimit = math.MaxInt32

// tenantOwnerScanAttempts bounds how many times HasActiveOwner lists the
// tenant while users are being deleted under it before it reports an error.
const tenantOwnerScanAttempts = 5

// tenantOwnerRoleNames are the names a tenant's administrator role carries:
// tenant_admin, and the built-in Admin role a self-registrant and an accepted
// owner invite are bound to.
var tenantOwnerRoleNames = []string{string(AdminRoleTenantAdmin), qrdbsdk.RoleNameAdmin}

// TenantOwnerRoleIDs returns the IDs of tenantID's own administrator roles,
// the roles that make their holder the tenant's owner. Each is resolved from
// its name in the tenant and kept only when the stored role belongs to that
// tenant, so another tenant's role of the same name is never one of them. A
// tenant whose roles are not seeded yet has none.
func (s *IdentityStore) TenantOwnerRoleIDs(ctx context.Context, tenantID string) ([]string, error) {
	var ids []string
	for _, name := range tenantOwnerRoleNames {
		role, err := s.GetRoleByName(ctx, tenantID, name)
		if err != nil {
			if dberrors.IsNotFound(err) {
				continue
			}
			return nil, api.NewOperationFailedError("resolve owner role "+name, err)
		}
		if role != nil && role.ID != "" && strings.EqualFold(role.TenantID, tenantID) {
			ids = append(ids, role.ID)
		}
	}
	return ids, nil
}

// HasActiveOwner reports whether tenantID has an active owner: at least
// one enabled user, one whose lifecycle lets it authenticate, holding the
// tenant's administrator role, through its role list or a role binding in the
// tenant (EffectiveRoleIDs). A pending invitee is not an owner until it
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
	ownerRoleIDs, err := s.TenantOwnerRoleIDs(ctx, tenantID)
	if err != nil {
		return false, err
	}
	// The whole tenant is listed in one window. Offset pages are not a
	// snapshot: users added and removed between two pages move an owner that
	// was active throughout across a page boundary unread, on every scan. A
	// backend that lists the membership and then reads each user reports a
	// user deleted in between as not found; the list is then taken again,
	// and one that never settles is an error, never "no owner".
	var users []*User
	for range tenantOwnerScanAttempts {
		users, err = s.ListUsers(ctx, tenantID, ListOptions{Limit: tenantOwnerListLimit})
		if err == nil || !dberrors.IsNotFound(err) {
			break
		}
	}
	if err != nil {
		return false, api.NewOperationFailedError("scan tenant owners", err)
	}
	for _, user := range users {
		if excluding && user.ID == exclude || !user.CanAuthenticate() {
			continue
		}
		if slices.ContainsFunc(EffectiveRoleIDs(user), func(id string) bool { return slices.Contains(ownerRoleIDs, id) }) {
			return true, nil
		}
	}
	return false, nil
}

// CreateFirstOwnerInvite creates a pending user and its one-time invite for a
// tenant that has no active owner yet. The system tenant may invite only a
// tenant's first owner. The call takes the tenant's first-owner claim before
// it checks ownership, so no provisioning, activation or other first-owner
// invite runs for the tenant meanwhile on any node; a claim another
// transition holds refuses with ErrTenantOwnerClaimed and a tenant that
// already has an active owner with ErrTenantHasActiveOwner, and nothing is
// written. On success the claim passes to the invitee until its invite
// expires, so the tenant has one live first-owner invite at a time and only
// that invitee's activation resumes the claim. A call that fails gives the
// claim back, so the tenant can still be given an owner.
func (s *IdentityStore) CreateFirstOwnerInvite(ctx context.Context, tenantID string, opts CreateUserOptions,
	invites InviteStore, ttl time.Duration) (*User, string, *InviteRecord, error) {
	holder, err := NewTenantOwnerHolder("invite")
	if err != nil {
		return nil, "", nil, err
	}
	claim, err := s.ClaimTenantOwner(ctx, tenantID, holder, TenantOwnerTransitionTTL)
	if err != nil {
		return nil, "", nil, err
	}
	handedOver := false
	defer func() {
		// A claim handed to the invitee stays with it; any other end of
		// the call frees the tenant.
		if !handedOver {
			EndTenantOwnerClaim(ctx, claim, false)
		}
	}()

	owned, err := s.HasActiveOwner(ctx, tenantID)
	if err != nil {
		return nil, "", nil, err
	}
	if owned {
		return nil, "", nil, ErrTenantHasActiveOwner
	}

	user, token, record, err := s.createInvitedUser(ctx, tenantID, opts, invites, ttl, false)
	if err != nil {
		return nil, "", nil, err
	}

	owned, err = s.HasActiveOwner(ctx, tenantID)
	if err == nil && owned {
		err = ErrTenantHasActiveOwner
	}
	if err == nil {
		err = claim.HandOver(ctx, TenantOwnerInviteHolder(user.ID), record.ExpiresAt)
	}
	if err == nil {
		handedOver = true
		return user, token, record, nil
	}
	return nil, "", nil, s.rollbackInvitedUser(ctx, tenantID, user.ID, invites, token, err)
}
