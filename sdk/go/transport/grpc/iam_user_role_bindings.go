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

package grpc

import (
	"context"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// userRoleBindingTarget reads the tenant and user a role-binding verb names.
// user_id is required; the tenant check is the server's.
func userRoleBindingTarget(op string, req interface{}) (map[string]interface{}, string, string, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, "", "", errors.NewInvalidInput(op, "invalid request type")
	}
	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")
	if userID == "" {
		return nil, "", "", errors.NewInvalidInput(op, "user_id is required")
	}
	return reqMap, tenantID, userID, nil
}

// handleListUserRoleBindings lists a user's role bindings. The reply is
// {"role_bindings":[{"roleID","tenantID"}]}, the shape go-qrdb's
// RoleBinding decodes, with a non-nil list when the user holds none.
func (h *iamHandler) handleListUserRoleBindings(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	const op = "handleListUserRoleBindings"
	_, tenantID, userID, err := userRoleBindingTarget(op, req)
	if err != nil {
		return nil, err
	}
	resp, err := client.ListUserRoleBindings(ctx, &iampb.ListUserRoleBindingsRequest{
		TenantId: tenantID,
		UserId:   userID,
	})
	if err != nil {
		return nil, convertGRPCError(err, op)
	}
	out := make([]map[string]interface{}, 0, len(resp.GetRoleBindings()))
	for _, b := range resp.GetRoleBindings() {
		out = append(out, map[string]interface{}{
			"roleID":   b.GetRoleId(),
			"tenantID": b.GetTenantId(),
		})
	}
	return map[string]interface{}{"role_bindings": out}, nil
}

// handleAddUserRoleBinding binds a role to a user.
func (h *iamHandler) handleAddUserRoleBinding(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	const op = "handleAddUserRoleBinding"
	reqMap, tenantID, userID, err := userRoleBindingTarget(op, req)
	if err != nil {
		return nil, err
	}
	roleID, _ := getString(reqMap, "role_id")
	bindingTenantID, _ := getString(reqMap, "binding_tenant_id")
	if _, err := client.AddUserRoleBinding(ctx, &iampb.AddUserRoleBindingRequest{
		TenantId:        tenantID,
		UserId:          userID,
		RoleId:          roleID,
		BindingTenantId: bindingTenantID,
	}); err != nil {
		return nil, convertGRPCError(err, op)
	}
	return map[string]interface{}{"success": true}, nil
}

// handleRemoveUserRoleBinding unbinds a role from a user.
func (h *iamHandler) handleRemoveUserRoleBinding(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	const op = "handleRemoveUserRoleBinding"
	reqMap, tenantID, userID, err := userRoleBindingTarget(op, req)
	if err != nil {
		return nil, err
	}
	roleID, _ := getString(reqMap, "role_id")
	bindingTenantID, _ := getString(reqMap, "binding_tenant_id")
	if _, err := client.RemoveUserRoleBinding(ctx, &iampb.RemoveUserRoleBindingRequest{
		TenantId:        tenantID,
		UserId:          userID,
		RoleId:          roleID,
		BindingTenantId: bindingTenantID,
	}); err != nil {
		return nil, convertGRPCError(err, op)
	}
	return map[string]interface{}{"success": true}, nil
}
