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
)

// roleBindingTenant is the tenant a binding is bound in: its own TenantID,
// or the user's tenant when that is blank.
func roleBindingTenant(b qrdbsdk.RoleBinding, userTenantID string) string {
	if t := strings.TrimSpace(b.TenantID); t != "" {
		return t
	}
	return userTenantID
}

// sameRoleBinding reports whether a and b name the same role in the same
// tenant. Tenant IDs compare case-insensitively, as go-qrdb folds them.
func sameRoleBinding(a, b qrdbsdk.RoleBinding) bool {
	return a.RoleID == b.RoleID && strings.EqualFold(a.TenantID, b.TenantID)
}

// resolveRoleBinding validates b, fills a blank TenantID with the user's
// tenant, and checks the role exists in that tenant. It adds no tenant rule
// of its own: whether the user may hold a binding in another tenant is
// go-qrdb's decision at the user update.
func (s *IdentityStore) resolveRoleBinding(ctx context.Context, userTenantID string, b qrdbsdk.RoleBinding) (qrdbsdk.RoleBinding, error) {
	if err := validateRoleID(b.RoleID); err != nil {
		return qrdbsdk.RoleBinding{}, err
	}
	b.TenantID = roleBindingTenant(b, userTenantID)
	if err := validateTenantID(b.TenantID); err != nil {
		return qrdbsdk.RoleBinding{}, err
	}
	if _, err := s.GetRole(ctx, b.TenantID, b.RoleID); err != nil {
		return qrdbsdk.RoleBinding{}, err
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
// tenant when blank). The role must exist in that tenant; a binding the user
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
	user, err := s.userStorage.GetUser(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	for _, have := range user.RoleBindings {
		if sameRoleBinding(have, resolved) {
			return ErrRoleBindingAlreadyBound
		}
	}
	next := append(slices.Clone(user.RoleBindings), resolved)
	user.RoleBindings = next
	user.Updated = time.Now().UTC()
	if err := s.writeUserRoleBindings(ctx, user); err != nil {
		return api.NewOperationFailedError("update user", err)
	}
	return nil
}

// RemoveUserRoleBinding removes the user's binding to b.RoleID in b.TenantID
// (the user's tenant when blank). A binding the user does not hold returns
// ErrRoleBindingNotBound. The role need not still exist, so a binding to a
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
	b.TenantID = roleBindingTenant(b, tenantID)
	user, err := s.userStorage.GetUser(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	next := make([]qrdbsdk.RoleBinding, 0, len(user.RoleBindings))
	found := false
	for _, have := range user.RoleBindings {
		if sameRoleBinding(have, b) {
			found = true
			continue
		}
		next = append(next, have)
	}
	if !found {
		return ErrRoleBindingNotBound
	}
	user.RoleBindings = next
	user.Updated = time.Now().UTC()
	if err := s.writeUserRoleBindings(ctx, user); err != nil {
		return api.NewOperationFailedError("update user", err)
	}
	return nil
}
