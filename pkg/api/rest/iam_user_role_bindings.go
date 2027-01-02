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
	"net/url"

	"github.com/go-chi/chi/v5"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// userRoleBindingMaxBody caps an add request's body: it carries two IDs.
const userRoleBindingMaxBody = 64 << 10

// roleBindingTarget resolves the user's tenant, tenant_id from the URL
// (through urlTenantData), and the user ID. It writes the error response and
// returns ok=false on any refusal.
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

// roleBindingRoleParam returns the {role} route parameter decoded exactly
// once (see decodedURLParam).
func roleBindingRoleParam(r *http.Request) (string, bool) {
	return decodedURLParam(r, "role")
}

// decodedURLParam returns the named route parameter decoded exactly once.
// chi routes on the escaped path when the URL has one (an escaped "/" in a
// parameter sets RawPath), so the parameter is still escaped there and is
// unescaped here; otherwise chi already matched the decoded path.
func decodedURLParam(r *http.Request, param string) (string, bool) {
	value := chi.URLParam(r, param)
	if r.URL.RawPath == "" {
		return value, true
	}
	decoded, err := url.PathUnescape(value)
	if err != nil {
		return "", false
	}
	return decoded, true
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
// with body {"role_id", "binding_tenant_id"}, at most userRoleBindingMaxBody
// bytes. The binding tenant must be blank (the URL's tenant) or the URL's
// tenant: the write is authorized there only, so any other is refused with
// 403 before the role is looked up. The caller's stored roles:assign grant is
// rechecked.
func (h *IAMHandler) AddUserRoleBinding(w http.ResponseWriter, r *http.Request) {
	ctx, tenantID, userID, ok := h.roleBindingTarget(w, r)
	if !ok {
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, userRoleBindingMaxBody))
	if err != nil {
		if IsMaxBytesError(err) {
			RespondIAMError(w, r, http.StatusRequestEntityTooLarge,
				NewIAMAPIError(ErrBadRequest, "request body too large"))
			return
		}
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
	if err := iam.CheckRoleBindingTenant(tenantID, req.BindingTenantID); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	store, ok := h.roleBindingStore(w, r, ctx)
	if !ok {
		return
	}
	if !h.authorizeUserWrite(w, r, tenantID, roleAssignmentResource, roleAssignmentAction) {
		return
	}
	binding := qrdbsdk.RoleBinding{RoleID: req.RoleID, TenantID: req.BindingTenantID}
	if err := store.AddUserRoleBinding(ctx, tenantID, userID, binding); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	RespondNoContent(w, r)
}

// RemoveUserRoleBinding handles DELETE
// /api/v1/tenants/{tenant_id}/users/{user_id}/role-bindings/{role}, the
// binding tenant from the binding_tenant_id query (blank is the URL's
// tenant, and no other is accepted), the role ID from the path decoded once.
// The caller's stored
// roles:unassign grant is rechecked.
func (h *IAMHandler) RemoveUserRoleBinding(w http.ResponseWriter, r *http.Request) {
	ctx, tenantID, userID, ok := h.roleBindingTarget(w, r)
	if !ok {
		return
	}
	roleID, ok := roleBindingRoleParam(r)
	if !ok {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "invalid role ID escape"))
		return
	}
	if roleID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "role ID is required"))
		return
	}
	bindingTenant := r.URL.Query().Get("binding_tenant_id")
	if err := iam.CheckRoleBindingTenant(tenantID, bindingTenant); err != nil {
		h.server.handleServiceError(w, r, err)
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
