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

package iam

import (
	"context"
	"slices"
	"strings"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

var (
	// ErrRoleBindingAlreadyBound is returned when adding a role binding the
	// user already holds.
	ErrRoleBindingAlreadyBound = &dberrors.QBError{
		Code: dberrors.ErrAlreadyExists,
		Op:   "iam.role.binding",
		Err:  &IAMMessageError{Message: "role binding already bound"},
	}

	// ErrRoleBindingNotBound is returned when removing a role binding the
	// user does not hold.
	ErrRoleBindingNotBound = &dberrors.QBError{
		Code: dberrors.ErrNotFound,
		Op:   "iam.role.binding",
		Err:  &IAMMessageError{Message: "role binding not bound"},
	}

	// ErrRoleBindingCrossTenant is returned when a role-binding write names a
	// binding tenant other than the user's own. Every transport authorizes a
	// binding write in the user's tenant only, so a binding into another
	// tenant would be granted by a caller who holds nothing there.
	ErrRoleBindingCrossTenant = &dberrors.QBError{
		Code: dberrors.ErrCrossTenantAccess,
		Op:   "iam.role.binding",
		Err:  &IAMMessageError{Message: "binding_tenant_id must be blank or the user's tenant"},
	}
)

// CheckRoleBindingTenant refuses, with ErrRoleBindingCrossTenant, a binding
// tenant that is neither blank nor the user's tenant (compared
// case-insensitively, as go-qrdb folds tenant IDs). Transports call it before
// they authorize a binding write, which they do in the user's tenant; the
// IdentityStore applies it again to every binding it writes.
func CheckRoleBindingTenant(userTenantID, bindingTenantID string) error {
	t := strings.TrimSpace(bindingTenantID)
	if t == "" || strings.EqualFold(t, strings.TrimSpace(userTenantID)) {
		return nil
	}
	return ErrRoleBindingCrossTenant
}

// roleBindingTenant is the tenant a binding is bound in: its own TenantID,
// or the user's tenant when that is blank.
func roleBindingTenant(b qrdbsdk.RoleBinding, userTenantID string) string {
	if t := strings.TrimSpace(b.TenantID); t != "" {
		return t
	}
	return userTenantID
}

// sameStoredRoleBinding reports whether the stored binding have names the
// same role in the same tenant as the resolved binding want. A blank stored
// tenant is the user's tenant. Tenant IDs compare case-insensitively, as
// go-qrdb folds them.
func sameStoredRoleBinding(have, want qrdbsdk.RoleBinding, userTenantID string) bool {
	return have.RoleID == want.RoleID && strings.EqualFold(roleBindingTenant(have, userTenantID), want.TenantID)
}

// errRoleBindingsContended is the cause when every swap attempt lost to a
// concurrent role-binding change. The caller may simply retry.
var errRoleBindingsContended = &dberrors.QBError{
	Code: dberrors.ErrAborted,
	Op:   "iam.user.role_bindings",
	Err:  &IAMMessageError{Message: "role bindings changed concurrently; retry"},
}

// updateUserRoleBindings reads the user's role bindings, applies edit to a
// fresh copy and writes the result. On a store that implements
// UserRoleBindingsSwapper the write only lands over the bindings that were
// read; a lost swap re-reads and re-applies edit (so its decision always
// matches what is stored), up to roleSwapAttempts times. An error from edit
// is returned as is; a write failure is wrapped as an "update user"
// operation failure.
func (s *IdentityStore) updateUserRoleBindings(ctx context.Context, tenantID string, userID uint64, edit func(bindings []qrdbsdk.RoleBinding) ([]qrdbsdk.RoleBinding, error)) error {
	swapper, canSwap := s.userStorage.(UserRoleBindingsSwapper)
	for attempt := 1; ; attempt++ {
		user, err := s.userStorage.GetUser(ctx, tenantID, userID)
		if err != nil {
			return err
		}
		prev := slices.Clone(user.RoleBindings)
		next, err := edit(slices.Clone(user.RoleBindings))
		if err != nil {
			return err
		}

		if !canSwap {
			user.RoleBindings = next
			user.Updated = time.Now().UTC()
			if err := s.writeUserRoleBindings(ctx, user); err != nil {
				return api.NewOperationFailedError("update user", err)
			}
			return nil
		}

		swapped, err := swapper.SwapUserRoleBindings(ctx, tenantID, userID, prev, next)
		if err != nil {
			return api.NewOperationFailedError("update user", err)
		}
		if swapped {
			return nil
		}
		if attempt >= roleSwapAttempts {
			return api.NewOperationFailedError("update user", errRoleBindingsContended)
		}
	}
}

// EffectiveRoleIDs returns the IDs of the roles user holds in their own
// tenant: user.Roles followed by the RoleID of each binding bound in the
// user's tenant, duplicates dropped and first-seen order kept. It is nil for
// a nil user. A binding into another tenant is not a role of the token's
// tenant and is left out.
func EffectiveRoleIDs(user *User) []string {
	if user == nil {
		return nil
	}
	var ids []string
	add := func(id string) {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, id := range user.Roles {
		add(id)
	}
	for _, b := range user.RoleBindings {
		if strings.EqualFold(roleBindingTenant(b, user.TenantID), user.TenantID) {
			add(b.RoleID)
		}
	}
	return ids
}

// resolveRoleBinding validates b, refuses a binding tenant other than the
// user's (ErrRoleBindingCrossTenant) before any role lookup, fills a blank
// TenantID with the user's tenant, and checks the role exists and belongs to
// that tenant. Ownership is checked on the returned record, because the role
// store looks a role up by its global ID: a role that exists only in another
// tenant is refused with ErrRoleNotFound, the same error an absent role
// gives, so its existence is not revealed.
func (s *IdentityStore) resolveRoleBinding(ctx context.Context, userTenantID string, b qrdbsdk.RoleBinding) (qrdbsdk.RoleBinding, error) {
	if err := validateRoleID(b.RoleID); err != nil {
		return qrdbsdk.RoleBinding{}, err
	}
	if err := CheckRoleBindingTenant(userTenantID, b.TenantID); err != nil {
		return qrdbsdk.RoleBinding{}, err
	}
	b.TenantID = roleBindingTenant(b, userTenantID)
	if err := validateTenantID(b.TenantID); err != nil {
		return qrdbsdk.RoleBinding{}, err
	}
	role, err := s.GetRole(ctx, b.TenantID, b.RoleID)
	if err != nil {
		return qrdbsdk.RoleBinding{}, err
	}
	if role == nil || !strings.EqualFold(role.TenantID, b.TenantID) {
		return qrdbsdk.RoleBinding{}, ErrRoleNotFound
	}
	return b, nil
}

// resolveRoleBindings resolves every binding before any write. The result is
// never nil, so an empty input clears the user's bindings.
func (s *IdentityStore) resolveRoleBindings(ctx context.Context, userTenantID string, in []qrdbsdk.RoleBinding) ([]qrdbsdk.RoleBinding, error) {
	out := make([]qrdbsdk.RoleBinding, 0, len(in))
	for _, b := range in {
		resolved, err := s.resolveRoleBinding(ctx, userTenantID, b)
		if err != nil {
			return nil, err
		}
		out = append(out, resolved)
	}
	return out, nil
}

// writeUserRoleBindings writes user's role bindings. A store that implements
// PartialUserUpdater writes only that field, so the role list, lifecycle and
// every other field are left as stored; any other store gets the whole user.
func (s *IdentityStore) writeUserRoleBindings(ctx context.Context, user *User) error {
	if p, ok := s.userStorage.(PartialUserUpdater); ok {
		_, err := p.UpdateUserFields(ctx, user, UserFieldRoleBindings)
		return err
	}
	return s.userStorage.UpdateUser(ctx, user)
}

// ListUserRoleBindings returns the user's go-qrdb tenant-scoped role
// bindings.
func (s *IdentityStore) ListUserRoleBindings(ctx context.Context, tenantID string, userID uint64) ([]qrdbsdk.RoleBinding, error) {
	if err := validateTenantID(tenantID); err != nil {
		return nil, err
	}
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	user, err := s.userStorage.GetUser(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	return slices.Clone(user.RoleBindings), nil
}

// AddUserRoleBinding binds the user to b.RoleID in b.TenantID (the user's
// tenant when blank; any other tenant is refused with
// ErrRoleBindingCrossTenant). The role must exist in that tenant; a binding the user
// already holds returns ErrRoleBindingAlreadyBound. Only the role-binding
// field is written.
func (s *IdentityStore) AddUserRoleBinding(ctx context.Context, tenantID string, userID uint64, b qrdbsdk.RoleBinding) error {
	if err := validateTenantID(tenantID); err != nil {
		return err
	}
	if err := validateUserID(userID); err != nil {
		return err
	}
	resolved, err := s.resolveRoleBinding(ctx, tenantID, b)
	if err != nil {
		return err
	}
	return s.updateUserRoleBindings(ctx, tenantID, userID, func(bindings []qrdbsdk.RoleBinding) ([]qrdbsdk.RoleBinding, error) {
		for _, have := range bindings {
			if sameStoredRoleBinding(have, resolved, tenantID) {
				return nil, ErrRoleBindingAlreadyBound
			}
		}
		return append(bindings, resolved), nil
	})
}

// AddUserRoleBindingBounded binds the user to b, as AddUserRoleBinding does,
// only when check allows granting the bound role (the role ceiling, #2866).
// A binding contributes to EffectiveRoleIDs exactly as an assignment does, so
// both representations are bounded alike: the role is read and decided inside
// the write, on every attempt, before the swap (AssignRoleBounded). A nil
// check fails closed with *RoleCeilingUnavailableError.
func (s *IdentityStore) AddUserRoleBindingBounded(ctx context.Context, tenantID string, userID uint64, b qrdbsdk.RoleBinding, check RoleGrantCheck) error {
	if err := validateTenantID(tenantID); err != nil {
		return err
	}
	if err := validateUserID(userID); err != nil {
		return err
	}
	if check == nil {
		return &RoleCeilingUnavailableError{}
	}
	resolved, err := s.resolveRoleBinding(ctx, tenantID, b)
	if err != nil {
		return err
	}
	// The role definition decided on cannot change before the swap commits
	// (role_grant_lock.go).
	defer HoldRoleGrants([]string{resolved.RoleID})()
	return s.updateUserRoleBindings(ctx, tenantID, userID, func(bindings []qrdbsdk.RoleBinding) ([]qrdbsdk.RoleBinding, error) {
		if err := s.checkGrantedRole(ctx, resolved.TenantID, resolved.RoleID, check); err != nil {
			return nil, err
		}
		for _, have := range bindings {
			if sameStoredRoleBinding(have, resolved, tenantID) {
				return nil, ErrRoleBindingAlreadyBound
			}
		}
		return append(bindings, resolved), nil
	})
}

// RemoveUserRoleBinding removes the user's binding to b.RoleID in b.TenantID
// (the user's tenant when blank). A binding tenant other than the user's is
// refused with ErrRoleBindingCrossTenant, as AddUserRoleBinding refuses it.
// A binding the user does not hold returns ErrRoleBindingNotBound. The role need not still exist, so a binding to a
// deleted role can be removed. Only the role-binding field is written.
func (s *IdentityStore) RemoveUserRoleBinding(ctx context.Context, tenantID string, userID uint64, b qrdbsdk.RoleBinding) error {
	if err := validateTenantID(tenantID); err != nil {
		return err
	}
	if err := validateUserID(userID); err != nil {
		return err
	}
	if err := validateRoleID(b.RoleID); err != nil {
		return err
	}
	if err := CheckRoleBindingTenant(tenantID, b.TenantID); err != nil {
		return err
	}
	b.TenantID = roleBindingTenant(b, tenantID)
	return s.updateUserRoleBindings(ctx, tenantID, userID, func(bindings []qrdbsdk.RoleBinding) ([]qrdbsdk.RoleBinding, error) {
		next := make([]qrdbsdk.RoleBinding, 0, len(bindings))
		found := false
		for _, have := range bindings {
			if sameStoredRoleBinding(have, b, tenantID) {
				found = true
				continue
			}
			next = append(next, have)
		}
		if !found {
			return nil, ErrRoleBindingNotBound
		}
		return next, nil
	})
}
