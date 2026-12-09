//go:build rest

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

package rest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// roleBindingTenantOp names the tenant check on a binding's tenant.
const roleBindingTenantOp = "rest.IAM.role_binding"

// roleBindingTarget resolves the tenant the user and its binding live in:
// tenant_id from the URL (through urlTenantData), the user ID, and the
// binding's tenant, which must be blank or that same tenant. It writes the
// error response and returns ok=false on any refusal.
func (h *IAMHandler) roleBindingTarget(w http.ResponseWriter, r *http.Request) (context.Context, string, uint64, bool) {
	if chi.URLParam(r, "tenant_id") == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return nil, "", 0, false
	}
	ctx, tenantID, ok := h.server.urlTenantData(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return nil, "", 0, false
	}
	userID, ok := requireUserIDParam(w, r)
	if !ok {
		return nil, "", 0, false
	}
	return ctx, tenantID, userID, true
}

// roleBindingTenant checks a requested binding tenant against the URL's
// tenant: blank means that tenant, and any other tenant is refused.
func (h *IAMHandler) roleBindingTenant(w http.ResponseWriter, r *http.Request, ctx context.Context, tenantID, requested string) (string, bool) {
	bindingTenant, err := tenantctx.Target(tenantctx.WithTenant(ctx, tenantID), roleBindingTenantOp, requested)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return "", false
	}
	return bindingTenant, true
}

// roleBindingStore returns the identity store, writing the error response
// when it is not available.
func (h *IAMHandler) roleBindingStore(w http.ResponseWriter, r *http.Request, ctx context.Context) (*iam.IdentityStore, bool) {
	identityStore, ok := h.server.service.(interface {
		GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not available"))
		return nil, false
	}
	store, err := identityStore.GetIdentityStore(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return nil, false
	}
	if store == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "identity store not initialized"))
		return nil, false
	}
	return store, true
}

// ListUserRoleBindings handles GET /api/v1/tenants/{tenant_id}/users/{user_id}/role-bindings.
// It answers {"role_bindings": [...]}, an empty list when the user holds none.
func (h *IAMHandler) ListUserRoleBindings(w http.ResponseWriter, r *http.Request) {
	ctx, tenantID, userID, ok := h.roleBindingTarget(w, r)
	if !ok {
		return
	}
	store, ok := h.roleBindingStore(w, r, ctx)
	if !ok {
		return
	}
	bindings, err := store.ListUserRoleBindings(ctx, tenantID, userID)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if bindings == nil {
		bindings = []qrdbsdk.RoleBinding{}
	}
	RespondJSON(w, r, http.StatusOK, map[string]any{"role_bindings": bindings})
}

// AddUserRoleBinding handles POST /api/v1/tenants/{tenant_id}/users/{user_id}/role-bindings
// with body {"role_id", "binding_tenant_id"}. The binding tenant must be blank
// or the URL's tenant; the caller's stored roles:assign grant is rechecked.
func (h *IAMHandler) AddUserRoleBinding(w http.ResponseWriter, r *http.Request) {
	ctx, tenantID, userID, ok := h.roleBindingTarget(w, r)
	if !ok {
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "failed to read request body"))
		return
	}
	defer r.Body.Close()

	var req struct {
		RoleID          string `json:"role_id"`
		BindingTenantID string `json:"binding_tenant_id"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "invalid JSON body"))
		return
	}
	if req.RoleID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "role_id is required"))
		return
	}
	bindingTenant, ok := h.roleBindingTenant(w, r, ctx, tenantID, req.BindingTenantID)
	if !ok {
		return
	}

	store, ok := h.roleBindingStore(w, r, ctx)
	if !ok {
		return
	}
	if !h.authorizeUserWrite(w, r, tenantID, roleAssignmentResource, roleAssignmentAction) {
		return
	}
	binding := qrdbsdk.RoleBinding{RoleID: req.RoleID, TenantID: bindingTenant}
	if err := store.AddUserRoleBinding(ctx, tenantID, userID, binding); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	RespondNoContent(w, r)
}

// RemoveUserRoleBinding handles DELETE
// /api/v1/tenants/{tenant_id}/users/{user_id}/role-bindings/{role}, the
// binding tenant from the binding_tenant_id query (blank or the URL's
// tenant). The caller's stored roles:unassign grant is rechecked.
func (h *IAMHandler) RemoveUserRoleBinding(w http.ResponseWriter, r *http.Request) {
	ctx, tenantID, userID, ok := h.roleBindingTarget(w, r)
	if !ok {
		return
	}
	roleID := chi.URLParam(r, "role")
	if roleID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "role ID is required"))
		return
	}
	bindingTenant, ok := h.roleBindingTenant(w, r, ctx, tenantID, r.URL.Query().Get("binding_tenant_id"))
	if !ok {
		return
	}

	store, ok := h.roleBindingStore(w, r, ctx)
	if !ok {
		return
	}
	if !h.authorizeUserWrite(w, r, tenantID, roleAssignmentResource, roleUnassignmentAction) {
		return
	}
	binding := qrdbsdk.RoleBinding{RoleID: roleID, TenantID: bindingTenant}
	if err := store.RemoveUserRoleBinding(ctx, tenantID, userID, binding); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	RespondNoContent(w, r)
}
