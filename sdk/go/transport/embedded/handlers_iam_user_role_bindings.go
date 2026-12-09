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

package embedded

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// handleIAMUserListRoleBindings serves quicbaas.IAM.User/ListRoleBindings:
// the user's tenant-scoped role bindings, as {"role_bindings": [...]} with a
// non-nil slice so an empty list encodes as [].
func handleIAMUserListRoleBindings(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	const method = "ListRoleBindings"
	store, err := identityStoreFor(ctx, svc)
	if err != nil {
		return nil, err
	}
	tenantID, _ := iamRequestField(req, "TenantID")
	userID, _ := iamRequestField(req, "UserID")
	if tenantID == "" || userID == "" {
		return nil, NewInvalidRequestTypeError(iamUserService, method,
			"struct with TenantID + UserID fields", typeNameOf(req))
	}
	id, err := parseIAMUserID(iamUserService, method, userID)
	if err != nil {
		return nil, err
	}
	bindings, err := store.ListUserRoleBindings(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	if bindings == nil {
		bindings = []qrdbsdk.RoleBinding{}
	}
	return map[string]interface{}{"role_bindings": bindings}, nil
}

// handleIAMUserAddRoleBinding serves quicbaas.IAM.User/AddRoleBinding.
func handleIAMUserAddRoleBinding(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	store, tenantID, userID, binding, err := iamUserRoleBindingRequest(ctx, svc, req, "AddRoleBinding")
	if err != nil {
		return nil, err
	}
	if err := store.AddUserRoleBinding(ctx, tenantID, userID, binding); err != nil {
		return nil, err
	}
	return iamUserSuccess, nil
}

// handleIAMUserRemoveRoleBinding serves quicbaas.IAM.User/RemoveRoleBinding.
func handleIAMUserRemoveRoleBinding(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	store, tenantID, userID, binding, err := iamUserRoleBindingRequest(ctx, svc, req, "RemoveRoleBinding")
	if err != nil {
		return nil, err
	}
	if err := store.RemoveUserRoleBinding(ctx, tenantID, userID, binding); err != nil {
		return nil, err
	}
	return iamUserSuccess, nil
}

// iamUserRoleBindingRequest reads TenantID, UserID, RoleID and the optional
// BindingTenantID of an add or remove request. A binding may name only the
// user's own tenant: a blank BindingTenantID resolves to TenantID, and any
// other tenant is refused with a forbidden *tenantctx.CrossTenantError before
// the store is called.
func iamUserRoleBindingRequest(ctx context.Context, svc service.QuicBaaS, req interface{}, method string) (*iam.IdentityStore, string, uint64, qrdbsdk.RoleBinding, error) {
	store, tenantID, userID, roleID, err := iamUserRoleRequest(ctx, svc, req, method)
	if err != nil {
		return nil, "", 0, qrdbsdk.RoleBinding{}, err
	}
	requested, _ := iamRequestField(req, "BindingTenantID")
	bindingTenant, err := tenantctx.Target(tenantctx.WithTenant(ctx, tenantID), iamUserService+"/"+method, requested)
	if err != nil {
		return nil, "", 0, qrdbsdk.RoleBinding{}, err
	}
	return store, tenantID, userID, qrdbsdk.RoleBinding{RoleID: roleID, TenantID: bindingTenant}, nil
}
