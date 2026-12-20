//go:build mcp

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

package mcp

import (
	"context"
	"strconv"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// identityStoreAccessor is implemented by services that expose the IAM
// identity store directly (the production service does; REST reaches it the
// same way).
type identityStoreAccessor interface {
	GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
}

// IdentityStoreUnavailableError is returned when the service has no identity
// store to serve the role-binding tools from.
type IdentityStoreUnavailableError struct {
	Reason string
}

func (e *IdentityStoreUnavailableError) Error() string {
	return "identity store unavailable: " + e.Reason
}

func (r *ToolRegistry) getIdentityStore(ctx context.Context) (*iam.IdentityStore, error) {
	accessor, ok := r.service.(identityStoreAccessor)
	if !ok {
		return nil, &IdentityStoreUnavailableError{Reason: "service does not expose the identity store"}
	}
	store, err := accessor.GetIdentityStore(ctx)
	if err != nil {
		return nil, api.NewOperationFailedError("get identity store", err)
	}
	if store == nil {
		return nil, &IdentityStoreUnavailableError{Reason: "identity store not configured"}
	}
	return store, nil
}

func roleBindingSchema(withRole bool) map[string]interface{} {
	props := map[string]interface{}{
		"tenant_id": map[string]interface{}{
			"type":        "string",
			"description": "Owning tenant ID",
		},
		"user_id": map[string]interface{}{
			"type":        "string",
			"description": "User identifier",
		},
	}
	required := []string{"tenant_id", "user_id"}
	if withRole {
		props["role_id"] = map[string]interface{}{
			"type":        "string",
			"description": "Role identifier",
		}
		props["binding_tenant_id"] = map[string]interface{}{
			"type":        "string",
			"description": "Tenant the role belongs to (blank means the user's tenant)",
		}
		required = append(required, "role_id")
	}
	return map[string]interface{}{
		"type":       "object",
		"properties": props,
		"required":   required,
	}
}

// registerUserRoleBindingTools registers the tools that list, add and remove
// a user's tenant-scoped role bindings.
func (r *ToolRegistry) registerUserRoleBindingTools() {
	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_user_list_role_bindings",
		Description: "List a user's role bindings",
		InputSchema: roleBindingSchema(false),
	})
	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_user_add_role_binding",
		Description: "Bind a role to a user",
		InputSchema: roleBindingSchema(true),
	})
	r.addTool(ToolDefinition{
		Name:        "quicbaas_iam_user_remove_role_binding",
		Description: "Remove a role binding from a user",
		InputSchema: roleBindingSchema(true),
	})
}

func (r *ToolRegistry) executeIAMUserListRoleBindings(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	userID, err := getUserID(args)
	if err != nil {
		return nil, err
	}
	store, err := r.getIdentityStore(ctx)
	if err != nil {
		return nil, err
	}
	bindings, err := store.ListUserRoleBindings(ctx, getString(args, "tenant_id"), userID)
	if err != nil {
		return nil, err
	}
	if bindings == nil {
		bindings = []qrdbsdk.RoleBinding{}
	}
	return map[string]interface{}{"role_bindings": bindings}, nil
}

func (r *ToolRegistry) executeIAMUserAddRoleBinding(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	// The caller must hold every permission the bound role grants (#2866),
	// decided inside the write on the role it binds.
	return r.changeUserRoleBinding(ctx, args, roleAssignmentAction, func(s *iam.IdentityStore, tenantID string, userID uint64, b qrdbsdk.RoleBinding) error {
		if err := s.AddUserRoleBindingBounded(ctx, tenantID, userID, b, r.roleGrantCheck(ctx, tenantID)); err != nil {
			if isRoleCeilingResult(err) {
				return &RoleCeilingDeniedError{Cause: err}
			}
			return err
		}
		return nil
	})
}

func (r *ToolRegistry) executeIAMUserRemoveRoleBinding(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	return r.changeUserRoleBinding(ctx, args, "unassign", func(s *iam.IdentityStore, tenantID string, userID uint64, b qrdbsdk.RoleBinding) error {
		return s.RemoveUserRoleBinding(ctx, tenantID, userID, b)
	})
}

// changeUserRoleBinding resolves the arguments shared by add and remove and
// applies change. The caller's stored grant of roles:action in the user's
// tenant is rechecked before the write, as REST does, so a token that still
// carries a revoked grant is refused. The binding tenant must be blank (the
// user's tenant) or the user's tenant: the grant is checked there only, so
// any other is refused (iam.ErrRoleBindingCrossTenant) before the grant
// check and any role lookup.
func (r *ToolRegistry) changeUserRoleBinding(ctx context.Context, args map[string]interface{}, action string,
	change func(*iam.IdentityStore, string, uint64, qrdbsdk.RoleBinding) error) (interface{}, error) {
	userID, err := getUserID(args)
	if err != nil {
		return nil, err
	}
	tenantID := getString(args, "tenant_id")
	if err := iam.CheckRoleBindingTenant(tenantID, getString(args, "binding_tenant_id")); err != nil {
		return nil, err
	}
	if err := r.authorizeUserWrite(ctx, tenantID, roleAssignmentResource, action); err != nil {
		return nil, err
	}
	store, err := r.getIdentityStore(ctx)
	if err != nil {
		return nil, err
	}
	roleID := getString(args, "role_id")
	bindingTenant := getString(args, "binding_tenant_id")
	if bindingTenant == "" {
		bindingTenant = tenantID
	}
	if err := change(store, tenantID, userID, qrdbsdk.RoleBinding{RoleID: roleID, TenantID: bindingTenant}); err != nil {
		return nil, err
	}
	return map[string]interface{}{
		"success":           true,
		"tenant_id":         tenantID,
		"user_id":           strconv.FormatUint(userID, 10),
		"role_id":           roleID,
		"binding_tenant_id": bindingTenant,
	}, nil
}
