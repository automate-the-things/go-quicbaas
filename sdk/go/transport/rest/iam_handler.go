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
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/adminlimits"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/bodysecret"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/auditcategory"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/graceperiod"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/iamlist"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/policyloaderror"
)

// IAM service prefixes for routing.
const (
	iamUserServicePrefix       = "quicbaas.IAM.User"
	iamTenantServicePrefix     = "quicbaas.IAM.Tenant"
	iamRoleServicePrefix       = "quicbaas.IAM.Role"
	iamPolicyServicePrefix     = "quicbaas.IAM.Policy"
	iamAppServicePrefix        = "quicbaas.IAM.App"
	iamSessionServicePrefix    = "quicbaas.IAM.Session"
	iamAuditServicePrefix      = "quicbaas.IAM.Audit"
	iamAdminServicePrefix      = "quicbaas.IAM.Admin"
	iamGDPRServicePrefix       = "quicbaas.IAM.GDPR"
	iamPEPServicePrefix        = "quicbaas.IAM.PEP"
	iamMFAServicePrefix        = "quicbaas.IAM.MFA"
	iamFederationServicePrefix = "quicbaas.IAM.Federation"
	iamIdentityServicePrefix   = "quicbaas.IAM.Identity"
	iamWebAuthnServicePrefix   = "quicbaas.IAM.WebAuthn"
	iamInviteServicePrefix     = "quicbaas.IAM.Invite"
)

// isIAMService checks if the service name is an IAM service.
func isIAMService(service string) bool {
	return strings.HasPrefix(service, "quicbaas.IAM.")
}

// iamRESTHandler handles IAM service requests over REST.
type iamRESTHandler struct {
	transport *Transport
}

// newIAMRESTHandler creates a new IAM REST handler.
func newIAMRESTHandler(t *Transport) *iamRESTHandler {
	return &iamRESTHandler{transport: t}
}

// handleRequest routes IAM requests to the appropriate handler.
func (h *iamRESTHandler) handleRequest(ctx context.Context, service, method string, req interface{}) (interface{}, error) {
	switch {
	case strings.HasPrefix(service, iamUserServicePrefix):
		return h.handleUserRequest(ctx, method, req)
	case strings.HasPrefix(service, iamTenantServicePrefix):
		return h.handleTenantRequest(ctx, method, req)
	case strings.HasPrefix(service, iamRoleServicePrefix):
		return h.handleRoleRequest(ctx, method, req)
	case strings.HasPrefix(service, iamPolicyServicePrefix):
		return h.handlePolicyRequest(ctx, method, req)
	case strings.HasPrefix(service, iamAppServicePrefix):
		return h.handleAppRequest(ctx, method, req)
	case strings.HasPrefix(service, iamSessionServicePrefix):
		return h.handleSessionRequest(ctx, method, req)
	case strings.HasPrefix(service, iamAuditServicePrefix):
		return h.handleAuditRequest(ctx, method, req)
	case strings.HasPrefix(service, iamAdminServicePrefix):
		return h.handleAdminRequest(ctx, method, req)
	case strings.HasPrefix(service, iamGDPRServicePrefix):
		return h.handleGDPRRequest(ctx, method, req)
	case strings.HasPrefix(service, iamPEPServicePrefix):
		return h.handlePEPRequest(ctx, method, req)
	case strings.HasPrefix(service, iamMFAServicePrefix):
		return h.handleMFARequest(ctx, method, req)
	case strings.HasPrefix(service, iamFederationServicePrefix):
		return h.handleFederationRequest(ctx, method, req)
	case strings.HasPrefix(service, iamIdentityServicePrefix):
		return h.handleIdentityRequest(ctx, method, req)
	case strings.HasPrefix(service, iamWebAuthnServicePrefix):
		return h.handleWebAuthnRequest(ctx, method, req)
	case strings.HasPrefix(service, iamInviteServicePrefix):
		return h.handleInviteRequest(ctx, method, req)
	default:
		return nil, errors.NewUnimplemented("iamRESTHandler.handleRequest",
			"unsupported IAM service: "+service)
	}
}

// handleUserRequest handles User service requests.
func (h *iamRESTHandler) handleUserRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	reqMap, err := toMap(req)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, "iamRESTHandler.handleUserRequest", "invalid request")
	}

	tenantID := getString(reqMap, "tenant_id")
	if tenantID == "" {
		return nil, errors.NewInvalidInput("iamRESTHandler.handleUserRequest", "tenant_id is required")
	}

	switch method {
	case "Create":
		// POST /api/v1/tenants/{tenant_id}/users
		innerReq := getMap(reqMap, "request")
		// Map SDK field names to REST API field names
		body := mapUserCreateRequest(innerReq)
		return h.doRequest(ctx, http.MethodPost, "/api/v1/tenants/"+tenantID+"/users", body)

	case "Get":
		// GET /api/v1/tenants/{tenant_id}/users/{user_id}
		userID := getString(reqMap, "user_id")
		if userID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleUserRequest", "user_id is required")
		}
		return h.doRequest(ctx, http.MethodGet, "/api/v1/tenants/"+tenantID+"/users/"+userID, nil)

	case "GetByEmail":
		// GET /api/v1/tenants/{tenant_id}/users?email={email}
		email := getString(reqMap, "email")
		if email == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleUserRequest", "email is required")
		}
		return h.doRequest(ctx, http.MethodGet, "/api/v1/tenants/"+tenantID+"/users?email="+email, nil)

	case "FindByUsername":
		// GET /api/v1/tenants/{tenant_id}/users?username={username}
		username := getString(reqMap, "username")
		if username == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleUserRequest", "username is required")
		}
		return h.doRequest(ctx, http.MethodGet, "/api/v1/tenants/"+tenantID+"/users?username="+username, nil)

	case "Update":
		// PUT /api/v1/tenants/{tenant_id}/users/{user_id}
		userID := getString(reqMap, "user_id")
		if userID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleUserRequest", "user_id is required")
		}
		innerReq := getMap(reqMap, "request")
		body := mapUserUpdateRequest(innerReq)
		return h.doRequest(ctx, http.MethodPut, "/api/v1/tenants/"+tenantID+"/users/"+userID, body)

	case "Delete":
		// DELETE /api/v1/tenants/{tenant_id}/users/{user_id}
		userID := getString(reqMap, "user_id")
		if userID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleUserRequest", "user_id is required")
		}
		return h.doRequest(ctx, http.MethodDelete, "/api/v1/tenants/"+tenantID+"/users/"+userID, nil)

	case "List":
		// GET /api/v1/tenants/{tenant_id}/users?limit=&offset=
		page, pageErr := iamlist.FromRequest("iamRESTHandler.handleUserRequest", getMap(reqMap, "request"))
		if pageErr != nil {
			return nil, pageErr
		}
		query := url.Values{}
		query.Set("limit", strconv.Itoa(page.Limit()))
		query.Set("offset", strconv.Itoa(page.Offset))
		resp, listErr := h.doRequest(ctx, http.MethodGet, "/api/v1/tenants/"+tenantID+"/users?"+query.Encode(), nil)
		if listErr != nil {
			return nil, listErr
		}
		return page.Trim(resp, "users"), nil

	case "AssignRole":
		// POST /api/v1/tenants/{tenant_id}/users/{user_id}/roles
		userID := getString(reqMap, "user_id")
		roleID := getString(reqMap, "role_id")
		if userID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleUserRequest", "user_id is required")
		}
		body := map[string]interface{}{"role_id": roleID}
		return h.doRequest(ctx, http.MethodPost, "/api/v1/tenants/"+tenantID+"/users/"+userID+"/roles", body)

	case "RevokeRole":
		// DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/roles/{role}
		userID := getString(reqMap, "user_id")
		roleID := getString(reqMap, "role_id")
		if userID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleUserRequest", "user_id is required")
		}
		return h.doRequest(ctx, http.MethodDelete, "/api/v1/tenants/"+tenantID+"/users/"+userID+"/roles/"+roleID, nil)

	case "ListRoleBindings", "AddRoleBinding", "RemoveRoleBinding":
		return h.handleUserRoleBindingRequest(ctx, method, tenantID, reqMap)

	case "Approve", "Reject":
		// POST /api/v1/iam/users/{user_id}/approve?tenant_id={tenant_id}
		// POST /api/v1/iam/users/{user_id}/reject?tenant_id={tenant_id}, body {"reason": ...}
		userID := getString(reqMap, "user_id")
		if userID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleUserRequest", "user_id is required")
		}
		verb := "/approve"
		var body interface{}
		if method == "Reject" {
			verb = "/reject"
			if reason := getString(reqMap, "reason"); reason != "" {
				body = map[string]interface{}{"reason": reason}
			}
		}
		path := "/api/v1/iam/users/" + url.PathEscape(userID) + verb + "?tenant_id=" + url.QueryEscape(tenantID)
		resp, decisionErr := h.doRequest(ctx, http.MethodPost, path, body)
		if decisionErr != nil {
			return nil, decisionErr
		}
		// The client reads only the error; a decoded object or an empty
		// body is success, so hand back a map either way.
		if m, ok := resp.(map[string]interface{}); ok {
			return m, nil
		}
		return map[string]interface{}{}, nil

	default:
		return nil, errors.NewUnimplemented("iamRESTHandler.handleUserRequest", "unsupported method: "+method)
	}
}

// handleUserRoleBindingRequest maps the user role-binding verbs onto
// /api/v1/tenants/{tenant_id}/users/{user_id}/role-bindings:
//
//	ListRoleBindings  GET    .../role-bindings
//	AddRoleBinding    POST   .../role-bindings, body {"role_id", "binding_tenant_id"}
//	RemoveRoleBinding DELETE .../role-bindings/{role}?binding_tenant_id=...
//
// A blank binding tenant is left off the body and the query, so the server
// scopes the binding to the user's own tenant.
func (h *iamRESTHandler) handleUserRoleBindingRequest(ctx context.Context, method, tenantID string, reqMap map[string]interface{}) (interface{}, error) {
	const op = "iamRESTHandler.handleUserRoleBindingRequest"
	userID := getString(reqMap, "user_id")
	if userID == "" {
		return nil, errors.NewInvalidInput(op, "user_id is required")
	}
	path := "/api/v1/tenants/" + url.PathEscape(tenantID) + "/users/" + url.PathEscape(userID) + "/role-bindings"
	roleID := getString(reqMap, "role_id")
	bindingTenantID := getString(reqMap, "binding_tenant_id")

	switch method {
	case "ListRoleBindings":
		return h.doRequest(ctx, http.MethodGet, path, nil)
	case "AddRoleBinding":
		if roleID == "" {
			return nil, errors.NewInvalidInput(op, "role_id is required")
		}
		body := map[string]interface{}{"role_id": roleID}
		if bindingTenantID != "" {
			body["binding_tenant_id"] = bindingTenantID
		}
		return h.doRequest(ctx, http.MethodPost, path, body)
	default: // RemoveRoleBinding
		if roleID == "" {
			return nil, errors.NewInvalidInput(op, "role_id is required")
		}
		path += "/" + url.PathEscape(roleID)
		if bindingTenantID != "" {
			path += "?binding_tenant_id=" + url.QueryEscape(bindingTenantID)
		}
		return h.doRequest(ctx, http.MethodDelete, path, nil)
	}
}

// handleTenantRequest handles Tenant service requests.
func (h *iamRESTHandler) handleTenantRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	reqMap, err := toMap(req)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, "iamRESTHandler.handleTenantRequest", "invalid request")
	}

	switch method {
	case "Create":
		// POST /api/v1/tenants
		innerReq := getMap(reqMap, "request")
		if innerReq == nil {
			innerReq = reqMap
		}
		body := mapTenantCreateRequest(innerReq)
		return h.doRequest(ctx, http.MethodPost, "/api/v1/tenants", body)

	case "Get":
		// GET /api/v1/tenants/{tenant_id}
		tenantID := getString(reqMap, "tenant_id")
		if tenantID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleTenantRequest", "tenant_id is required")
		}
		return h.doRequest(ctx, http.MethodGet, "/api/v1/tenants/"+tenantID, nil)

	case "Update":
		// PUT /api/v1/tenants/{tenant_id}
		tenantID := getString(reqMap, "tenant_id")
		if tenantID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleTenantRequest", "tenant_id is required")
		}
		innerReq := getMap(reqMap, "request")
		if innerReq == nil {
			innerReq = reqMap
		}
		body := mapTenantUpdateRequest(innerReq)
		return h.doRequest(ctx, http.MethodPut, "/api/v1/tenants/"+tenantID, body)

	case "Delete":
		// DELETE /api/v1/tenants/{tenant_id}
		tenantID := getString(reqMap, "tenant_id")
		if tenantID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleTenantRequest", "tenant_id is required")
		}
		return h.doRequest(ctx, http.MethodDelete, "/api/v1/tenants/"+tenantID, nil)

	case "List":
		// GET /api/v1/tenants?limit=&offset=
		page, pageErr := iamlist.FromRequest("iamRESTHandler.handleTenantRequest", reqMap)
		if pageErr != nil {
			return nil, pageErr
		}
		query := url.Values{}
		query.Set("limit", strconv.Itoa(page.Limit()))
		query.Set("offset", strconv.Itoa(page.Offset))
		resp, listErr := h.doRequest(ctx, http.MethodGet, "/api/v1/tenants?"+query.Encode(), nil)
		if listErr != nil {
			return nil, listErr
		}
		return page.Trim(resp, "tenants"), nil

	case "Provision":
		// POST /api/v1/tenants/{tenant_id}/provision
		tenantID := getString(reqMap, "tenant_id")
		if tenantID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleTenantRequest", "tenant_id is required")
		}
		return h.doRequest(ctx, http.MethodPost, "/api/v1/tenants/"+tenantID+"/provision", reqMap)

	default:
		return nil, errors.NewUnimplemented("iamRESTHandler.handleTenantRequest", "unsupported method: "+method)
	}
}

// handleRoleRequest handles Role service requests.
func (h *iamRESTHandler) handleRoleRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	reqMap, err := toMap(req)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, "iamRESTHandler.handleRoleRequest", "invalid request")
	}

	tenantID := getString(reqMap, "tenant_id")
	if tenantID == "" {
		return nil, errors.NewInvalidInput("iamRESTHandler.handleRoleRequest", "tenant_id is required")
	}

	switch method {
	case "Create":
		// POST /api/v1/tenants/{tenant_id}/roles
		innerReq := getMap(reqMap, "request")
		return h.doRequest(ctx, http.MethodPost, "/api/v1/tenants/"+tenantID+"/roles", innerReq)

	case "Get":
		// GET /api/v1/tenants/{tenant_id}/roles/{role_id}
		roleID := getString(reqMap, "role_id")
		if roleID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleRoleRequest", "role_id is required")
		}
		return h.doRequest(ctx, http.MethodGet, "/api/v1/tenants/"+tenantID+"/roles/"+roleID, nil)

	case "Update":
		// PUT /api/v1/tenants/{tenant_id}/roles/{role_id}
		roleID := getString(reqMap, "role_id")
		if roleID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleRoleRequest", "role_id is required")
		}
		innerReq := getMap(reqMap, "request")
		return h.doRequest(ctx, http.MethodPut, "/api/v1/tenants/"+tenantID+"/roles/"+roleID, innerReq)

	case "Delete":
		// DELETE /api/v1/tenants/{tenant_id}/roles/{role_id}
		roleID := getString(reqMap, "role_id")
		if roleID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleRoleRequest", "role_id is required")
		}
		return h.doRequest(ctx, http.MethodDelete, "/api/v1/tenants/"+tenantID+"/roles/"+roleID, nil)

	case "List":
		// GET /api/v1/tenants/{tenant_id}/roles?limit=&offset=
		page, pageErr := iamlist.FromRequest("iamRESTHandler.handleRoleRequest", getMap(reqMap, "request"))
		if pageErr != nil {
			return nil, pageErr
		}
		query := url.Values{}
		query.Set("limit", strconv.Itoa(page.Limit()))
		query.Set("offset", strconv.Itoa(page.Offset))
		resp, listErr := h.doRequest(ctx, http.MethodGet, "/api/v1/tenants/"+tenantID+"/roles?"+query.Encode(), nil)
		if listErr != nil {
			return nil, listErr
		}
		return page.Trim(resp, "roles"), nil

	case "Reconcile":
		// POST /api/v1/tenants/{tenant_id}/roles/reconcile
		return h.doRequest(ctx, http.MethodPost, "/api/v1/tenants/"+tenantID+"/roles/reconcile", nil)

	default:
		return nil, errors.NewUnimplemented("iamRESTHandler.handleRoleRequest", "unsupported method: "+method)
	}
}

// handlePolicyRequest handles Policy service requests.
func (h *iamRESTHandler) handlePolicyRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	reqMap, err := toMap(req)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, "iamRESTHandler.handlePolicyRequest", "invalid request")
	}

	tenantID := getString(reqMap, "tenant_id")
	if tenantID == "" {
		return nil, errors.NewInvalidInput("iamRESTHandler.handlePolicyRequest", "tenant_id is required")
	}

	switch method {
	case "Create":
		// POST /api/v1/tenants/{tenant_id}/policies
		innerReq := getMap(reqMap, "request")
		if innerReq == nil {
			innerReq = reqMap
		}
		resp, createErr := h.doRequest(ctx, http.MethodPost, "/api/v1/tenants/"+tenantID+"/policies", innerReq)
		if createErr != nil {
			return nil, createErr
		}
		return mapServerPolicyToSDK(resp), nil

	case "Get":
		// GET /api/v1/tenants/{tenant_id}/policies/{policy_name}
		policyName := getString(reqMap, "policy_name")
		if policyName == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handlePolicyRequest", "policy_name is required")
		}
		resp, getErr := h.doRequest(ctx, http.MethodGet, "/api/v1/tenants/"+tenantID+"/policies/"+policyName, nil)
		if getErr != nil {
			return nil, getErr
		}
		return mapServerPolicyToSDK(resp), nil

	case "Update":
		// PUT /api/v1/tenants/{tenant_id}/policies/{policy_name}
		policyName := getString(reqMap, "policy_name")
		if policyName == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handlePolicyRequest", "policy_name is required")
		}
		innerReq := getMap(reqMap, "request")
		if innerReq == nil {
			innerReq = reqMap
		}
		resp, updateErr := h.doRequest(ctx, http.MethodPut, "/api/v1/tenants/"+tenantID+"/policies/"+policyName, innerReq)
		if updateErr != nil {
			return nil, updateErr
		}
		return mapServerPolicyToSDK(resp), nil

	case "Delete":
		// DELETE /api/v1/tenants/{tenant_id}/policies/{policy_name}
		policyName := getString(reqMap, "policy_name")
		if policyName == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handlePolicyRequest", "policy_name is required")
		}
		return h.doRequest(ctx, http.MethodDelete, "/api/v1/tenants/"+tenantID+"/policies/"+policyName, nil)

	case "List":
		// GET /api/v1/tenants/{tenant_id}/policies?limit=&offset=
		// The request's limit and cursor (the decimal offset a previous page
		// returned) are forwarded, asking for one lookahead row so the reply
		// can say whether another page follows.
		limit, offset, windowErr := policyListWindow(getMap(reqMap, "request"))
		if windowErr != nil {
			return nil, windowErr
		}
		query := url.Values{}
		query.Set("limit", strconv.Itoa(limit+1))
		query.Set("offset", strconv.Itoa(offset))
		resp, listErr := h.doRequest(ctx, http.MethodGet, "/api/v1/tenants/"+tenantID+"/policies?"+query.Encode(), nil)
		if listErr != nil {
			return nil, listErr
		}
		return pagePolicyList(mapServerPolicyListToSDK(resp), limit, offset), nil

	case "Validate":
		// POST /api/v1/tenants/{tenant_id}/policies/validate
		// Extract policy from wrapper - the SDK sends {tenant_id, policy: {...}}
		innerReq := getMap(reqMap, "policy")
		if innerReq == nil {
			innerReq = getMap(reqMap, "request")
		}
		if innerReq == nil {
			innerReq = reqMap
		}
		path := "/api/v1/tenants/" + tenantID + "/policies/validate"
		// The name the server checks against metadata.name; empty is unchecked.
		if name := getString(reqMap, "name"); name != "" {
			path += "?name=" + url.QueryEscape(name)
		}
		return h.doRequest(ctx, http.MethodPost, path, innerReq)

	case "Test", "Simulate":
		// POST /api/v1/tenants/{tenant_id}/policies/test
		innerReq := getMap(reqMap, "request")
		if innerReq == nil {
			innerReq = reqMap
		}
		// Remove tenant_id from body since it's in the URL path
		delete(innerReq, "tenant_id")
		return h.doRequest(ctx, http.MethodPost, "/api/v1/tenants/"+tenantID+"/policies/test", innerReq)

	case "GetEffectivePermissions":
		// POST /api/v1/tenants/{tenant_id}/policies/effective-permissions
		sdkReq := getMap(reqMap, "request")
		body := mapEffectivePermissionsRequest(tenantID, sdkReq)
		resp, permErr := h.doRequest(ctx, http.MethodPost,
			"/api/v1/tenants/"+url.PathEscape(tenantID)+"/policies/effective-permissions", body)
		if permErr != nil {
			return nil, permErr
		}
		includeDenied, _ := sdkReq["include_denied"].(bool)
		return mapEffectivePermissionsResult(resp, includeDenied), nil

	default:
		return nil, errors.NewUnimplemented("iamRESTHandler.handlePolicyRequest", "unsupported method: "+method)
	}
}

// mapEffectivePermissionsRequest maps the SDK's EffectivePermissionsRequest
// fields onto the body quicbaasd's effective-permissions handler decodes:
// subject, resource_patterns (required), actions and include_deny_details.
func mapEffectivePermissionsRequest(tenantID string, sdkReq map[string]interface{}) map[string]interface{} {
	subject := getMap(sdkReq, "subject")
	if subject == nil {
		subject = map[string]interface{}{}
	}
	// The SDK subject type is a numeric enum the server subject does not carry.
	delete(subject, "type")
	if getString(subject, "tenant_id") == "" {
		subject["tenant_id"] = tenantID
	}

	body := map[string]interface{}{
		"subject":           subject,
		"resource_patterns": []string{iam.EffectiveResourcePattern(getString(sdkReq, "resource_type"))},
	}
	if actions := iam.EffectiveActions(getString(sdkReq, "action_pattern")); actions != nil {
		body["actions"] = actions
	}
	if include, ok := sdkReq["include_denied"].(bool); ok && include {
		body["include_deny_details"] = true
	}
	return body
}

// mapEffectivePermissionsResult maps the server's EffectivePermissionsResult
// (permissions keyed by resource pattern, each with allowed and denied
// actions and their source policies) onto the SDK's flat
// EffectivePermissionsResponse.
func mapEffectivePermissionsResult(resp interface{}, includeDenied bool) *iam.EffectivePermissionsResponse {
	out := &iam.EffectivePermissionsResponse{Permissions: []iam.EffectivePermission{}}
	m, ok := resp.(map[string]interface{})
	if !ok {
		return out
	}
	if ns, ok := m["evaluation_time_ns"].(float64); ok {
		out.EvaluationTimeNs = int64(ns)
	}

	perms, _ := m["permissions"].(map[string]interface{})
	patterns := make([]string, 0, len(perms))
	for pattern := range perms {
		patterns = append(patterns, pattern)
	}
	sort.Strings(patterns)

	evaluated := map[string]struct{}{}
	for _, pattern := range patterns {
		set, _ := perms[pattern].(map[string]interface{})
		sources, _ := set["sources"].(map[string]interface{})
		add := func(key string, effect iam.Effect) {
			actions, _ := set[key].([]interface{})
			for _, a := range actions {
				action, ok := a.(string)
				if !ok {
					continue
				}
				srcs := stringList(sources[action])
				for _, s := range srcs {
					evaluated[s] = struct{}{}
				}
				out.Permissions = append(out.Permissions, iam.EffectivePermission{
					Action:          action,
					ResourcePattern: pattern,
					Effect:          effect,
					SourcePolicies:  srcs,
				})
			}
		}
		add("allowed", iam.EffectAllow)
		// Deny entries only when the caller asked for them, as the other
		// transports do: IncludeDenied=false yields allow entries only.
		if includeDenied {
			add("denied", iam.EffectDeny)
		}
	}

	for name := range evaluated {
		out.EvaluatedPolicies = append(out.EvaluatedPolicies, name)
	}
	sort.Strings(out.EvaluatedPolicies)
	return out
}

// stringList returns the strings of a decoded JSON array.
func stringList(v interface{}) []string {
	items, _ := v.([]interface{})
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// handleAppRequest handles Application service requests.
func (h *iamRESTHandler) handleAppRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	reqMap, err := toMap(req)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, "iamRESTHandler.handleAppRequest", "invalid request")
	}

	tenantID := getString(reqMap, "tenant_id")
	if tenantID == "" {
		return nil, errors.NewInvalidInput("iamRESTHandler.handleAppRequest", "tenant_id is required")
	}

	switch method {
	case "Register":
		// POST /api/v1/tenants/{tenant_id}/apps
		innerReq := getMap(reqMap, "app")
		body := mapAppRegisterRequest(innerReq)
		return h.doRequest(ctx, http.MethodPost, "/api/v1/tenants/"+tenantID+"/apps", body)

	case "Get":
		// GET /api/v1/tenants/{tenant_id}/apps/{client_id}
		clientID := getString(reqMap, "client_id")
		if clientID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAppRequest", "client_id is required")
		}
		return h.doRequest(ctx, http.MethodGet, "/api/v1/tenants/"+tenantID+"/apps/"+clientID, nil)

	case "Update":
		// PUT /api/v1/tenants/{tenant_id}/apps/{client_id}
		clientID := getString(reqMap, "client_id")
		if clientID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAppRequest", "client_id is required")
		}
		innerReq := getMap(reqMap, "app")
		body := mapAppRegisterRequest(innerReq)
		return h.doRequest(ctx, http.MethodPut, "/api/v1/tenants/"+tenantID+"/apps/"+clientID, body)

	case "Delete":
		// DELETE /api/v1/tenants/{tenant_id}/apps/{client_id}
		clientID := getString(reqMap, "client_id")
		if clientID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAppRequest", "client_id is required")
		}
		return h.doRequest(ctx, http.MethodDelete, "/api/v1/tenants/"+tenantID+"/apps/"+clientID, nil)

	case "List":
		// GET /api/v1/tenants/{tenant_id}/apps?limit=&offset=
		return h.listAllApps(ctx, tenantID)

	case "RotateSecret":
		// POST /api/v1/tenants/{tenant_id}/apps/{client_id}/rotate-secret
		clientID := getString(reqMap, "client_id")
		if clientID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAppRequest", "client_id is required")
		}
		return h.doRequest(ctx, http.MethodPost, "/api/v1/tenants/"+tenantID+"/apps/"+clientID+"/rotate-secret", nil)

	case "ValidateCredentials":
		// POST /api/v1/iam/validate-client
		result, refusal, err := h.doCodedRequest(bodysecret.With(ctx), http.MethodPost, "/api/v1/iam/validate-client", map[string]interface{}{
			"tenant_id":     tenantID,
			"client_id":     getString(reqMap, "client_id"),
			"client_secret": getString(reqMap, "client_secret"),
		})
		if refusal.isInvalidClientCredentials() {
			return map[string]interface{}{"valid": false}, nil
		}
		return result, err

	default:
		return nil, errors.NewUnimplemented("iamRESTHandler.handleAppRequest", "unsupported method: "+method)
	}
}

// appListPageSize is the page size listAllApps requests: the largest limit
// the server's ListApps handler accepts.
const appListPageSize = 1000

// listAllApps reads every page of a tenant's application list. The SDK's
// App().List has no paging parameter and promises the whole list, while the
// server returns 100 applications to a request without a limit. The reply
// carries no total, so the walk ends at a page that is not full or that
// repeats only applications already read.
func (h *iamRESTHandler) listAllApps(ctx context.Context, tenantID string) (interface{}, error) {
	var first map[string]interface{}
	apps := []interface{}{}
	seen := map[string]bool{}
	for offset := 0; ; {
		query := url.Values{}
		query.Set("limit", strconv.Itoa(appListPageSize))
		query.Set("offset", strconv.Itoa(offset))
		resp, err := h.doRequest(ctx, http.MethodGet, "/api/v1/tenants/"+tenantID+"/apps?"+query.Encode(), nil)
		if err != nil {
			return nil, err
		}
		reply, _ := resp.(map[string]interface{})
		page, isList := reply["applications"].([]interface{})
		if first == nil {
			if !isList {
				return resp, nil
			}
			first = reply
		}

		foundNew := false
		for _, entry := range page {
			app, _ := entry.(map[string]interface{})
			if clientID := getString(app, "client_id"); clientID != "" {
				if seen[clientID] {
					continue
				}
				seen[clientID] = true
				foundNew = true
			}
			apps = append(apps, entry)
		}
		offset += len(page)
		if len(page) < appListPageSize || !foundNew {
			break
		}
	}

	first["applications"] = apps
	first["total_count"] = len(apps)
	delete(first, "apps")
	delete(first, "limit")
	delete(first, "offset")
	return first, nil
}

// handleSessionRequest handles Session service requests.
//
// List and RevokeAll are parameterized (tenant_id + user_id) operations: the
// SDK session client requires both identifiers and the gRPC transport serves
// them as PEP-authorized verbs against the named user. The REST mapping
// therefore targets the path-scoped admin surface
// /api/v1/tenants/{tenant_id}/users/{user_id}/sessions — NOT the self-scoped
// /api/v1/iam/sessions surface, which derives identity exclusively from the
// authenticated Subject and rejects user_id / tenant_id parameters that name
// anyone else. Get / Revoke / RevokeOthers (also accepted as RevokeOther)
// remain self-scoped; RevokeOthers sends only keep_session_id, because the
// route takes the tenant from the authenticated caller.
func (h *iamRESTHandler) handleSessionRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	reqMap, _ := toMap(req)

	switch method {
	case "List":
		// GET /api/v1/tenants/{tenant_id}/users/{user_id}/sessions?limit=N
		innerReq := getMap(reqMap, "request")
		if innerReq == nil {
			innerReq = reqMap
		}
		tenantID := getString(innerReq, "tenant_id")
		if tenantID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleSessionRequest", "tenant_id is required")
		}
		userID := getString(innerReq, "user_id")
		if userID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleSessionRequest", "user_id is required")
		}
		sessionPath := "/api/v1/tenants/" + tenantID + "/users/" + userID + "/sessions"
		if limit := sessionLimitParam(innerReq); limit != "" {
			sessionPath += "?limit=" + limit
		}
		return h.doRequest(ctx, http.MethodGet, sessionPath, nil)

	case "Get":
		// GET /api/v1/iam/sessions/{id}
		sessionID := getString(reqMap, "session_id")
		if sessionID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleSessionRequest", "session_id is required")
		}
		return h.doRequest(ctx, http.MethodGet, "/api/v1/iam/sessions/"+sessionID, nil)

	case "Revoke":
		// DELETE /api/v1/iam/sessions/{id}
		sessionID := getString(reqMap, "session_id")
		if sessionID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleSessionRequest", "session_id is required")
		}
		return h.doRequest(ctx, http.MethodDelete, "/api/v1/iam/sessions/"+sessionID, nil)

	case "RevokeAll":
		// DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/sessions
		tenantID := getString(reqMap, "tenant_id")
		if tenantID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleSessionRequest", "tenant_id is required")
		}
		userID := getString(reqMap, "user_id")
		if userID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleSessionRequest", "user_id is required")
		}
		return h.doRequest(ctx, http.MethodDelete, "/api/v1/tenants/"+tenantID+"/users/"+userID+"/sessions", nil)

	case "RevokeOther", "RevokeOthers":
		// POST /api/v1/iam/sessions/revoke-others
		keepSessionID := getString(reqMap, "keep_session_id")
		if keepSessionID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleSessionRequest", "keep_session_id is required")
		}
		return h.doRequest(ctx, http.MethodPost, "/api/v1/iam/sessions/revoke-others",
			map[string]interface{}{"keep_session_id": keepSessionID})

	default:
		return nil, errors.NewUnimplemented("iamRESTHandler.handleSessionRequest", "unsupported method: "+method)
	}
}

// sessionLimitParam extracts a positive limit value from a session request
// map as its query-parameter string form. It accepts the float64 shape JSON
// decoding produces and the string shape map-driven callers may supply; a
// missing, zero, or non-positive limit yields "".
func sessionLimitParam(reqMap map[string]interface{}) string {
	limitVal, ok := reqMap["limit"]
	if !ok {
		return ""
	}
	switch lv := limitVal.(type) {
	case float64:
		if int(lv) > 0 {
			return strconv.Itoa(int(lv))
		}
	case string:
		if lv != "" && lv != "0" {
			return lv
		}
	}
	return ""
}

// recordAuditWireRequest mirrors the SDK's unexported recordAuditRequest
// (sdk/go/client/iam/audit.go) for cross-package JSON decoding: this
// package cannot reference that unexported type directly, but Event's type
// (iam.AuditEvent) is exported and already JSON-tagged, so a local wrapper
// with the same wire shape decodes it faithfully — including EventType and
// Outcome as their proper enum types, not raw JSON numbers.
type recordAuditWireRequest struct {
	Event *iam.AuditEvent `json:"event"`
	Async bool            `json:"async"`
}

// deleteAuditWireRequest mirrors the SDK's unexported deleteAuditRequest
// envelope so the audit Delete criteria can be read from this package.
type deleteAuditWireRequest struct {
	Request *iam.AuditDeleteRequest `json:"request"`
}

// sdkAuditEventToServerWire converts an SDK client iam.AuditEvent into the
// JSON shape the server's pkg/iam.AuditEvent (RecordAuditEvent,
// pkg/api/rest/iam_audit.go) decodes: string enums (not the SDK's int
// codes), actor.user_id (not actor.id), resource.id (not target.id). It is
// the REST-transport twin of convertSDKAuditEventToProto
// (sdk/go/transport/grpc/iam_session_handlers.go).
func sdkAuditEventToServerWire(e *iam.AuditEvent) map[string]interface{} {
	wire := map[string]interface{}{
		"id":         e.ID,
		"tenant_id":  e.TenantID,
		"event_type": e.EventType.String(),
		"category":   auditcategory.ForEventType(e.EventType.String()),
		"action":     e.Action,
		"outcome":    e.Outcome.String(),
	}
	if e.Actor != nil {
		actor := map[string]interface{}{}
		if e.Actor.ID != "" {
			actor["user_id"] = e.Actor.ID
		}
		if e.Actor.IPAddress != "" {
			wire["ip_address"] = e.Actor.IPAddress
		}
		if e.Actor.UserAgent != "" {
			wire["user_agent"] = e.Actor.UserAgent
		}
		if len(actor) > 0 {
			wire["actor"] = actor
		}
	}
	resourceID := ""
	if e.Target != nil {
		resourceID = e.Target.ID
	} else if e.Resource != nil {
		resourceID = e.Resource.ID
	}
	if resourceID != "" {
		wire["resource"] = map[string]interface{}{"type": "resource", "id": resourceID}
	}
	if len(e.Details) > 0 {
		details := make(map[string]string, len(e.Details))
		for k, v := range e.Details {
			if s, ok := v.(string); ok {
				details[k] = s
			}
		}
		wire["details"] = details
	}
	if !e.Timestamp.IsZero() {
		wire["timestamp"] = e.Timestamp
	}
	return wire
}

// auditQueryParams returns the query parameters GET /api/v1/iam/audit reads.
// The route takes one event type, one category and one outcome.
func auditQueryParams(q *iam.AuditQuery) (url.Values, error) {
	eventType, category, outcome, err := q.Single()
	if err != nil {
		return nil, err
	}
	params := url.Values{}
	for name, v := range map[string]string{
		"tenant_id":   q.TenantID,
		"event_type":  eventType,
		"category":    category,
		"outcome":     outcome,
		"actor_id":    q.ActorID,
		"resource_id": q.ResourceID,
	} {
		if v != "" {
			params.Set(name, v)
		}
	}
	for name, t := range map[string]*time.Time{"start_time": q.StartTime, "end_time": q.EndTime} {
		if t != nil {
			params.Set(name, t.Format(time.RFC3339Nano))
		}
	}
	for name, n := range map[string]int{"limit": q.Limit, "offset": q.Offset} {
		if n > 0 {
			params.Set(name, strconv.Itoa(n))
		}
	}
	return params, nil
}

// handleAuditRequest handles Audit service requests.
func (h *iamRESTHandler) handleAuditRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	reqMap, err := toMap(req)
	if err != nil {
		return nil, errors.NewInvalidInput("iamRESTHandler.handleAuditRequest", "invalid request type")
	}

	switch method {
	case "Query":
		// GET /api/v1/iam/audit with query params
		auditPath := "/api/v1/iam/audit"
		// Extract filter fields for query params
		filterMap := getMap(reqMap, "filter")
		if filterMap == nil {
			filterMap = reqMap
		}
		query, err := iam.NewAuditQuery("REST", filterMap)
		if err != nil {
			return nil, err
		}
		params, err := auditQueryParams(query)
		if err != nil {
			return nil, err
		}
		if len(params) > 0 {
			auditPath += "?" + params.Encode()
		}
		return h.doRequest(ctx, http.MethodGet, auditPath, nil)

	case "Get":
		// GET /api/v1/iam/audit/{id}?tenant_id={tenant_id}
		eventID := getString(reqMap, "event_id")
		if eventID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAuditRequest", "event_id is required")
		}
		auditGetPath := "/api/v1/iam/audit/" + url.PathEscape(eventID)
		if tenantID := getString(reqMap, "tenant_id"); tenantID != "" {
			auditGetPath += "?" + url.Values{"tenant_id": {tenantID}}.Encode()
		}
		return h.doRequest(ctx, http.MethodGet, auditGetPath, nil)

	case "Record", "RecordAsync":
		// POST /api/v1/iam/audit. The SDK's rich client-side AuditEvent
		// (int enums, Actor.ID/Type, Target.ID) has a DIFFERENT wire shape
		// than the server's pkg/iam.AuditEvent RecordAuditEvent
		// (pkg/api/rest/iam_audit.go) decodes (string enums, Actor.UserID,
		// Resource.ID) — the same schema gap convertSDKAuditEventToProto
		// bridges on the gRPC transport (iam_session_handlers.go). req
		// cannot be type-asserted to the SDK's unexported recordAuditRequest
		// from this package, so it is re-decoded (via the exported
		// iam.AuditEvent type, which round-trips its enum fields correctly)
		// and re-shaped onto the server's wire contract.
		data, err := json.Marshal(req)
		if err != nil {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAuditRequest", "invalid request type")
		}
		var wire recordAuditWireRequest
		if err := json.Unmarshal(data, &wire); err != nil {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAuditRequest", "invalid request type")
		}
		if wire.Event == nil {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAuditRequest", "event is required")
		}
		return h.doRequest(ctx, http.MethodPost, "/api/v1/iam/audit", map[string]interface{}{
			"event": sdkAuditEventToServerWire(wire.Event),
			"async": wire.Async,
		})

	case "Delete":
		// DELETE /api/v1/iam/audit?tenant_id={tenant_id}&before={RFC3339}.
		// The server's DeleteOldAuditEvents (pkg/api/rest/iam_audit.go)
		// reads both from the query and has no dry run or event-type
		// filter, so a request asking for either is refused here, before
		// any request is sent, exactly as on MCP and embedded.
		data, err := json.Marshal(req)
		if err != nil {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAuditRequest", "invalid request type")
		}
		var wire deleteAuditWireRequest
		if err := json.Unmarshal(data, &wire); err != nil {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAuditRequest", "invalid request type")
		}
		if wire.Request == nil {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAuditRequest", "request is required")
		}
		if err := iam.RefuseUnsupportedAuditDeleteScope(wire.Request.DryRun, len(wire.Request.EventTypes)); err != nil {
			return nil, err
		}
		if wire.Request.Before.IsZero() {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAuditRequest", "before time is required")
		}
		query := url.Values{}
		if wire.Request.TenantID != "" {
			query.Set("tenant_id", wire.Request.TenantID)
		}
		query.Set("before", wire.Request.Before.UTC().Format(time.RFC3339Nano))
		return h.doRequest(ctx, http.MethodDelete, "/api/v1/iam/audit?"+query.Encode(), nil)

	default:
		return nil, errors.NewUnimplemented("iamRESTHandler.handleAuditRequest", "unsupported method: "+method)
	}
}

// handlePEPRequest handles PEP (Policy Enforcement Point) service requests.
func (h *iamRESTHandler) handlePEPRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	reqMap, _ := toMap(req)

	switch method {
	case "Check":
		// POST /api/v1/iam/check
		// Server expects CheckRequest fields: subject, action, resource, context
		body := getMap(reqMap, "request")
		if body == nil {
			body = getMap(reqMap, "check")
		}
		if body == nil {
			body = reqMap
		}
		return h.doRequest(ctx, http.MethodPost, "/api/v1/iam/check", body)

	case "CheckBatch":
		// POST /api/v1/iam/check/batch
		// Server expects {"checks": [...]}
		body := getMap(reqMap, "request")
		if body == nil {
			body = reqMap
		}
		// Map SDK "requests" field to server "checks" field
		if requests, ok := body["requests"]; ok {
			body["checks"] = requests
			delete(body, "requests")
		}
		return h.doRequest(ctx, http.MethodPost, "/api/v1/iam/check/batch", body)

	default:
		return nil, errors.NewUnimplemented("iamRESTHandler.handlePEPRequest", "unsupported method: "+method)
	}
}

// handleMFARequest handles MFA service requests.
func (h *iamRESTHandler) handleMFARequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	reqMap, err := toMap(req)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, "iamRESTHandler.handleMFARequest", "invalid request")
	}

	tenantID := getString(reqMap, "tenant_id")
	userID := getString(reqMap, "user_id")
	if tenantID == "" {
		return nil, errors.NewInvalidInput("iamRESTHandler.handleMFARequest", "tenant_id is required")
	}
	if userID == "" {
		return nil, errors.NewInvalidInput("iamRESTHandler.handleMFARequest", "user_id is required")
	}

	basePath := "/api/v1/tenants/" + tenantID + "/users/" + userID + "/mfa"

	switch method {
	case "BeginEnrollment", "BeginMFAEnrollment":
		// POST /api/v1/tenants/{tenant_id}/users/{user_id}/mfa/enroll
		// Server expects MFAEnrollRequest: {"method": "..."}
		enrollBody := map[string]interface{}{}
		if mfaMethod := getString(reqMap, "method"); mfaMethod != "" {
			enrollBody["method"] = mfaMethod
		}
		return h.doRequest(ctx, http.MethodPost, basePath+"/enroll", enrollBody)

	case "CompleteEnrollment", "CompleteMFAEnrollment":
		// POST /api/v1/tenants/{tenant_id}/users/{user_id}/mfa/verify
		// Server expects MFACompleteRequest: {"enrollment_id": "...", "code": "..."}
		verifyBody := map[string]interface{}{
			"enrollment_id": getString(reqMap, "enrollment_id"),
			"code":          getString(reqMap, "code"),
		}
		// The one-time code is in the body (#3153).
		return h.doRequest(bodysecret.With(ctx), http.MethodPost, basePath+"/verify", verifyBody)

	case "CancelEnrollment":
		// DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/mfa/enroll/{enrollment_id}
		enrollmentID := getString(reqMap, "enrollment_id")
		if enrollmentID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleMFARequest", "enrollment_id is required")
		}
		return h.doRequest(ctx, http.MethodDelete, basePath+"/enroll/"+enrollmentID, nil)

	case "GetStatus", "GetMFAStatus":
		// GET /api/v1/tenants/{tenant_id}/users/{user_id}/mfa
		return h.doRequest(ctx, http.MethodGet, basePath, nil)

	case "Disable", "DisableMFA":
		// DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/mfa
		return h.doRequest(ctx, http.MethodDelete, basePath, nil)

	case "BeginChallenge":
		// POST /api/v1/tenants/{tenant_id}/users/{user_id}/mfa/challenge
		// Server expects MFAChallengeRequest: {"session_token": "..."}
		challengeBody := map[string]interface{}{
			"session_token": getString(reqMap, "session_token"),
		}
		// The session token is in the body (#3153).
		return h.doRequest(bodysecret.With(ctx), http.MethodPost, basePath+"/challenge", challengeBody)

	case "VerifyChallenge":
		// POST /api/v1/tenants/{tenant_id}/users/{user_id}/mfa/verify-challenge
		// Server expects MFAVerifyRequest: {"challenge_id": "...", "code": "..."}
		verifyChallengeBody := map[string]interface{}{
			"challenge_id": getString(reqMap, "challenge_id"),
			"code":         getString(reqMap, "code"),
		}
		// The one-time code is in the body (#3153).
		return h.doRequest(bodysecret.With(ctx), http.MethodPost, basePath+"/verify-challenge", verifyChallengeBody)

	case "GenerateBackupCodes":
		// POST /api/v1/tenants/{tenant_id}/users/{user_id}/mfa/backup-codes
		return h.doRequest(ctx, http.MethodPost, basePath+"/backup-codes", nil)

	case "GetBackupCodeStatus":
		// GET /api/v1/tenants/{tenant_id}/users/{user_id}/mfa/backup-codes
		return h.doRequest(ctx, http.MethodGet, basePath+"/backup-codes", nil)

	default:
		return nil, errors.NewUnimplemented("iamRESTHandler.handleMFARequest", "unsupported method: "+method)
	}
}

// doAssignmentRequest is doRequest for a reply that carries admin assignments:
// their stored limits come back as the constraints the SDK reads.
func (h *iamRESTHandler) doAssignmentRequest(ctx context.Context, method, path string, body interface{}) (interface{}, error) {
	reply, err := h.doRequest(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	if err := adminlimits.Restore("iamRESTHandler.handleAdminRequest", reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// handleAdminRequest handles Admin (delegated administration) service requests.
func (h *iamRESTHandler) handleAdminRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	reqMap, _ := toMap(req)

	switch method {
	case "CreateAssignment":
		// POST /api/v1/admin/assignments
		fields := maps.Clone(reqMap)
		if err := adminlimits.Apply("iamRESTHandler.handleAdminRequest", fields); err != nil {
			return nil, err
		}
		return h.doAssignmentRequest(ctx, http.MethodPost, "/api/v1/admin/assignments", mapAdminCreateAssignmentRequest(fields))

	case "GetAssignment":
		// GET /api/v1/admin/assignments/{assignment_id}
		assignmentID := getString(reqMap, "assignment_id")
		if assignmentID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAdminRequest", "assignment_id is required")
		}
		return h.doAssignmentRequest(ctx, http.MethodGet, "/api/v1/admin/assignments/"+assignmentID, nil)

	case "UpdateAssignment":
		// PUT /api/v1/admin/assignments/{assignment_id}
		assignmentID := getString(reqMap, "assignment_id")
		if assignmentID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAdminRequest", "assignment_id is required")
		}
		body := getMap(reqMap, "update")
		if body == nil {
			body = reqMap
		}
		// Map SDK status field to server's active field
		// AdminAssignmentStatusActive = 0, StatusSuspended = 2
		if statusVal, ok := body["status"]; ok {
			switch s := statusVal.(type) {
			case float64:
				// 0 = active, anything else = inactive
				active := int(s) == 0
				body["active"] = active
			case int:
				active := s == 0
				body["active"] = active
			}
			delete(body, "status")
		}
		// An expiry the caller did not set must not reach the server, which
		// would store the zero time as one long past.
		if isZeroTimeValue(body["expires_at"]) {
			delete(body, "expires_at")
		}
		if err := adminlimits.Apply("iamRESTHandler.handleAdminRequest", body); err != nil {
			return nil, err
		}
		return h.doAssignmentRequest(ctx, http.MethodPut, "/api/v1/admin/assignments/"+assignmentID, body)

	case "DeleteAssignment":
		// DELETE /api/v1/admin/assignments/{assignment_id}
		assignmentID := getString(reqMap, "assignment_id")
		if assignmentID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAdminRequest", "assignment_id is required")
		}
		return h.doRequest(ctx, http.MethodDelete, "/api/v1/admin/assignments/"+assignmentID, nil)

	case "ListAssignments":
		// GET /api/v1/admin/assignments?active_only=...
		listPath := "/api/v1/admin/assignments"
		listQueryParts := []string{}

		// Extract filter from nested wrapper
		filterMap := getMap(reqMap, "filter")
		if filterMap == nil {
			filterMap = reqMap
		}

		// Check active_only directly
		if activeOnly, ok := filterMap["active_only"]; ok {
			if boolVal, isBool := activeOnly.(bool); isBool && boolVal {
				listQueryParts = append(listQueryParts, "active_only=true")
			}
		}

		// Map status filter to active_only: status 0 = AdminAssignmentStatusActive
		if statusVal, ok := filterMap["status"]; ok {
			switch s := statusVal.(type) {
			case float64:
				if int(s) == 0 {
					listQueryParts = append(listQueryParts, "active_only=true")
				}
			case int:
				if s == 0 {
					listQueryParts = append(listQueryParts, "active_only=true")
				}
			}
		}

		// Check include_expired and negate as active_only
		if includeExpired, ok := filterMap["include_expired"]; ok {
			if boolVal, isBool := includeExpired.(bool); isBool && !boolVal {
				listQueryParts = append(listQueryParts, "active_only=true")
			}
		}

		if userID := getString(filterMap, "user_id"); userID != "" {
			listQueryParts = append(listQueryParts, "user_id="+userID)
		}
		if userID := getString(filterMap, "admin_id"); userID != "" {
			listQueryParts = append(listQueryParts, "user_id="+userID)
		}
		if tenantID := getString(filterMap, "tenant_id"); tenantID != "" {
			listQueryParts = append(listQueryParts, "tenant_id="+tenantID)
		}
		if len(listQueryParts) > 0 {
			listPath += "?" + strings.Join(listQueryParts, "&")
		}
		return h.doAssignmentRequest(ctx, http.MethodGet, listPath, nil)

	case "CheckPermission":
		// POST /api/v1/admin/check-permission
		body := getMap(reqMap, "check")
		if body == nil {
			body = reqMap
		}
		return h.doRequest(ctx, http.MethodPost, "/api/v1/admin/check-permission", body)

	case "StartImpersonation":
		// POST /api/v1/admin/impersonation/start
		body := getMap(reqMap, "impersonation")
		if body == nil {
			body = reqMap
		}
		body = mapImpersonationRequest(body)
		return h.doRequest(ctx, http.MethodPost, "/api/v1/admin/impersonation/start", body)

	case "EndImpersonation":
		// POST /api/v1/admin/impersonation/{session_id}/end
		sessionID := getString(reqMap, "session_id")
		if sessionID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleAdminRequest", "session_id is required")
		}
		return h.doRequest(ctx, http.MethodPost, "/api/v1/admin/impersonation/"+sessionID+"/end", nil)

	case "GetActiveImpersonations", "ListActiveImpersonations":
		// GET /api/v1/admin/impersonation?active=true&admin_user_id=...
		listAdminUserID := getString(reqMap, "admin_user_id")
		listPath := "/api/v1/admin/impersonation?active=true"
		if listAdminUserID != "" {
			listPath += "&admin_user_id=" + listAdminUserID
		}
		return h.doRequest(ctx, http.MethodGet, listPath, nil)

	default:
		return nil, errors.NewUnimplemented("iamRESTHandler.handleAdminRequest", "unsupported method: "+method)
	}
}

// handleGDPRRequest handles GDPR compliance service requests.
func (h *iamRESTHandler) handleGDPRRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	reqMap, _ := toMap(req)

	tenantID := getString(reqMap, "tenant_id")
	userID := getString(reqMap, "user_id")
	if tenantID == "" {
		return nil, errors.NewInvalidInput("iamRESTHandler.handleGDPRRequest", "tenant_id is required")
	}
	if userID == "" {
		return nil, errors.NewInvalidInput("iamRESTHandler.handleGDPRRequest", "user_id is required")
	}

	basePath := "/api/v1/tenants/" + tenantID + "/users/" + userID + "/gdpr"

	switch method {
	case "GrantConsent":
		// POST /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/consent
		body := getMap(reqMap, "consent")
		if body == nil {
			body = reqMap
		}
		return h.doRequest(ctx, http.MethodPost, basePath+"/consent", body)

	case "WithdrawConsent":
		// PUT /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/consent/{purpose}/withdraw
		purpose := getString(reqMap, "purpose")
		if purpose == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleGDPRRequest", "purpose is required")
		}
		// Server expects optional {"ip_address": "...", "user_agent": "..."}
		withdrawBody := map[string]interface{}{}
		if ip := getString(reqMap, "ip_address"); ip != "" {
			withdrawBody["ip_address"] = ip
		}
		if ua := getString(reqMap, "user_agent"); ua != "" {
			withdrawBody["user_agent"] = ua
		}
		var withdrawReqBody interface{}
		if len(withdrawBody) > 0 {
			withdrawReqBody = withdrawBody
		}
		return h.doRequest(ctx, http.MethodPut, basePath+"/consent/"+purpose+"/withdraw", withdrawReqBody)

	case "GetConsent":
		// GET /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/consent/{purpose}
		purpose := getString(reqMap, "purpose")
		if purpose == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleGDPRRequest", "purpose is required")
		}
		return h.doRequest(ctx, http.MethodGet, basePath+"/consent/"+purpose, nil)

	case "ListConsents":
		// GET /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/consents
		resp, listErr := h.doRequest(ctx, http.MethodGet, basePath+"/consents", nil)
		if listErr != nil {
			return nil, listErr
		}
		// Server may return a JSON array directly; wrap in object for SDK compatibility.
		if arr, ok := resp.([]interface{}); ok {
			return map[string]interface{}{
				"consents":    arr,
				"total_count": len(arr),
			}, nil
		}
		return resp, nil

	case "RequestExport":
		// POST /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/export
		body := getMap(reqMap, "export")
		if body == nil {
			body = reqMap
		}
		// Convert format from SDK int enum to server string value.
		body = mapExportRequestBody(body, userID)
		return h.doRequest(ctx, http.MethodPost, basePath+"/export", body)

	case "GetExportStatus":
		// GET /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/export/{export_id}
		exportID := getString(reqMap, "export_id")
		if exportID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleGDPRRequest", "export_id is required")
		}
		return h.doRequest(ctx, http.MethodGet, basePath+"/export/"+exportID, nil)

	case "GenerateExport":
		// GET /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/export/{export_id}/download
		exportID := getString(reqMap, "export_id")
		if exportID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleGDPRRequest", "export_id is required")
		}
		return h.doRequest(ctx, http.MethodGet, basePath+"/export/"+exportID+"/download", nil)

	case "RequestDeletion":
		// POST /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/deletion
		body := getMap(reqMap, "deletion")
		if body == nil {
			body = reqMap
		}
		// The typed SDK sends ScheduledFor (absolute time); the server's
		// REST handler reads grace_period_days. Translate it to whole days,
		// rounded up so the window never ends before the requested time. A
		// time not in the future sends nothing, and the server applies its
		// default window.
		if _, hasGrace := body["grace_period_days"]; !hasGrace {
			if scheduledStr := getString(body, "scheduled_for"); scheduledStr != "" {
				if t, perr := time.Parse(time.RFC3339Nano, scheduledStr); perr == nil {
					if days := graceperiod.DaysUntil(t, time.Now()); days > 0 {
						body["grace_period_days"] = days
					}
				}
			}
		}
		// The typed SDK sends RetainCategories as retain_categories; the
		// server handler reads preserve_categories. An explicit
		// preserve_categories wins.
		if _, hasPreserve := body["preserve_categories"]; !hasPreserve {
			if retain, ok := body["retain_categories"]; ok {
				body["preserve_categories"] = retain
			}
		}
		delete(body, "retain_categories")
		return h.doRequest(ctx, http.MethodPost, basePath+"/deletion", body)

	case "CancelDeletion":
		// DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/deletion/{deletion_id}
		deletionID := getString(reqMap, "deletion_id")
		if deletionID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleGDPRRequest", "deletion_id is required")
		}
		return h.doRequest(ctx, http.MethodDelete, basePath+"/deletion/"+deletionID, nil)

	case "GetDeletionStatus":
		// GET /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/deletion/{deletion_id}
		deletionID := getString(reqMap, "deletion_id")
		if deletionID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleGDPRRequest", "deletion_id is required")
		}
		return h.doRequest(ctx, http.MethodGet, basePath+"/deletion/"+deletionID, nil)

	default:
		return nil, errors.NewUnimplemented("iamRESTHandler.handleGDPRRequest", "unsupported method: "+method)
	}
}

// handleFederationRequest handles Federation (identity provider management) service requests.
func (h *iamRESTHandler) handleFederationRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	reqMap, _ := toMap(req)

	tenantID := getString(reqMap, "tenant_id")
	if tenantID == "" {
		return nil, errors.NewInvalidInput("iamRESTHandler.handleFederationRequest", "tenant_id is required")
	}

	basePath := "/api/v1/tenants/" + tenantID + "/providers"

	switch method {
	case "CreateProvider":
		// POST /api/v1/tenants/{tenant_id}/providers
		// Server expects RegisterProviderOptions fields directly, not wrapped
		providerBody := getMap(reqMap, "provider")
		if providerBody == nil {
			providerBody = getMap(reqMap, "request")
		}
		if providerBody == nil {
			// Remove routing fields that are already in the URL path
			providerBody = make(map[string]interface{})
			for k, v := range reqMap {
				if k != "tenant_id" {
					providerBody[k] = v
				}
			}
		}
		providerBody = mapProviderCreateRequest(providerBody)
		// The body can hold the provider's client secret (#3153).
		return h.doRequest(bodysecret.With(ctx), http.MethodPost, basePath, providerBody)

	case "GetProvider":
		// GET /api/v1/tenants/{tenant_id}/providers/{provider_id}
		providerID := getString(reqMap, "provider_id")
		if providerID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleFederationRequest", "provider_id is required")
		}
		return h.doRequest(ctx, http.MethodGet, basePath+"/"+providerID, nil)

	case "UpdateProvider":
		// PUT /api/v1/tenants/{tenant_id}/providers/{provider_id}
		providerID := getString(reqMap, "provider_id")
		if providerID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleFederationRequest", "provider_id is required")
		}
		if typedProviderUpdateNamesEmailDomains(req) {
			return nil, errProviderUpdateEmailDomains()
		}
		if _, ok := reqMap["allowed_email_domains"]; ok {
			return nil, errProviderUpdateEmailDomains()
		}
		// Server expects UpdateProviderOptions fields directly, not wrapped
		updateBody := getMap(reqMap, "update")
		if updateBody == nil {
			updateBody = getMap(reqMap, "request")
		}
		if updateBody == nil {
			// Remove routing fields that are already in the URL path
			updateBody = make(map[string]interface{})
			for k, v := range reqMap {
				if k != "tenant_id" && k != "provider_id" {
					updateBody[k] = v
				}
			}
		}
		updateBody, err := mapProviderUpdateRequest(updateBody)
		if err != nil {
			return nil, err
		}
		// The body can hold the provider's client secret (#3153).
		return h.doRequest(bodysecret.With(ctx), http.MethodPut, basePath+"/"+providerID, updateBody)

	case "DeleteProvider":
		// DELETE /api/v1/tenants/{tenant_id}/providers/{provider_id}
		providerID := getString(reqMap, "provider_id")
		if providerID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleFederationRequest", "provider_id is required")
		}
		return h.doRequest(ctx, http.MethodDelete, basePath+"/"+providerID, nil)

	case "ListProviders":
		// GET /api/v1/tenants/{tenant_id}/providers
		resp, listErr := h.doRequest(ctx, http.MethodGet, basePath, nil)
		if listErr != nil {
			return nil, listErr
		}
		return extractProvidersFromResponse(resp), nil

	default:
		return nil, errors.NewUnimplemented("iamRESTHandler.handleFederationRequest", "unsupported method: "+method)
	}
}

// handleIdentityRequest handles Identity (account linking) service requests.
func (h *iamRESTHandler) handleIdentityRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	reqMap, _ := toMap(req)

	tenantID := getString(reqMap, "tenant_id")
	if tenantID == "" {
		return nil, errors.NewInvalidInput("iamRESTHandler.handleIdentityRequest", "tenant_id is required")
	}

	userID := getString(reqMap, "user_id")
	if userID == "" {
		return nil, errors.NewInvalidInput("iamRESTHandler.handleIdentityRequest", "user_id is required")
	}

	basePath := "/api/v1/tenants/" + tenantID + "/users/" + userID + "/links"

	switch method {
	case "LinkIdentity":
		// POST /api/v1/tenants/{tenant_id}/users/{user_id}/links
		// Server expects LinkAccountOptions: {"provider_id": "...", "external_id": "...",
		// "access_token": "...", "auth_code": "..."}. The CLI's auth code is the
		// OAuth callback code, not a bearer token: it travels as auth_code and the
		// server exchanges it at the provider's token endpoint before fetching claims.
		linkBody := map[string]interface{}{
			"provider_id": getString(reqMap, "provider_id"),
			"external_id": getString(reqMap, "external_id"),
		}
		if token := getString(reqMap, "access_token"); token != "" {
			linkBody["access_token"] = token
		} else if code := getString(reqMap, "auth_code"); code != "" {
			linkBody["auth_code"] = code
		}
		// The provider token or auth code is in the body (#3153).
		return h.doRequest(bodysecret.With(ctx), http.MethodPost, basePath, linkBody)

	case "UnlinkIdentity":
		// DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/links/{provider_id}
		providerID := getString(reqMap, "provider_id")
		if providerID == "" {
			return nil, errors.NewInvalidInput("iamRESTHandler.handleIdentityRequest", "provider_id is required")
		}
		return h.doRequest(ctx, http.MethodDelete, basePath+"/"+providerID, nil)

	case "ListUserIdentities":
		// GET /api/v1/tenants/{tenant_id}/users/{user_id}/links
		resp, listErr := h.doRequest(ctx, http.MethodGet, basePath, nil)
		if listErr != nil {
			return nil, listErr
		}
		return extractIdentitiesFromResponse(resp), nil

	default:
		return nil, errors.NewUnimplemented("iamRESTHandler.handleIdentityRequest", "unsupported method: "+method)
	}
}

// invalidClientCredentialsCode is the error code of the validate-client
// route's own refusal of a client ID and secret.
const invalidClientCredentialsCode = "invalid_client"

// restRefusal is the part of an error reply that is meant for a program. The
// zero value is a request that got no error reply, or one without a code.
type restRefusal struct {
	status int
	// code is the reply's "error" field and nothing else: a text the server
	// put in another field is never read as a code.
	code string
}

// isInvalidClientCredentials reports whether the reply is the validate-client
// route's verdict on the checked pair. The route answers 401 for it, as the
// server does for a caller it cannot authenticate; the error code tells the
// two apart (a refused caller gets "unauthorized"), and any other 401 stays an
// error.
func (r restRefusal) isInvalidClientCredentials() bool {
	return r.status == http.StatusUnauthorized && r.code == invalidClientCredentialsCode
}

// doRequest performs an HTTP request with the given method, path, and body.
func (h *iamRESTHandler) doRequest(ctx context.Context, httpMethod, path string, body interface{}) (interface{}, error) {
	result, _, err := h.doCodedRequest(ctx, httpMethod, path, body)
	return result, err
}

// doCodedRequest is doRequest for a call whose error reply carries a code the
// call acts on: it returns the reply's status and code beside the error.
func (h *iamRESTHandler) doCodedRequest(ctx context.Context, httpMethod, path string, body interface{}) (interface{}, restRefusal, error) {
	if h.transport.closed.Load() {
		return nil, restRefusal{}, errors.NewConnection("iamRESTHandler.doRequest", "transport is closed")
	}

	url := h.transport.baseURL + h.transport.basePath + path

	var reqBody io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, restRefusal{}, errors.Wrap(err, errors.CodeInvalidInput, "iamRESTHandler.doRequest", "failed to encode request body")
		}
		reqBody = bytes.NewReader(data)
	}

	httpReq, err := http.NewRequestWithContext(ctx, httpMethod, url, reqBody)
	if err != nil {
		return nil, restRefusal{}, errors.Wrap(err, errors.CodeInternal, "iamRESTHandler.doRequest", "failed to create HTTP request")
	}

	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	h.transport.mu.RLock()
	for k, v := range h.transport.headers {
		httpReq.Header.Set(k, v)
	}
	h.transport.mu.RUnlock()

	resp, err := h.transport.client.Do(httpReq)
	if err != nil {
		// The URL of an invite call holds the invite token.
		err = bodysecret.SanitizeError(httpReq.Context(), err)
		// A refusal of the shared credential policy is a policy decision,
		// not a connection failure (#3153).
		if stderrors.Is(err, sdktransport.ErrInsecureRedirect) || stderrors.Is(err, ErrPlaintextBearer) {
			return nil, restRefusal{}, h.transport.convertHTTPError(err, "iamRESTHandler.doRequest")
		}
		return nil, restRefusal{}, errors.Wrap(err, errors.CodeConnection, "iamRESTHandler.doRequest", "HTTP request failed")
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, restRefusal{}, errors.Wrap(err, errors.CodeInternal, "iamRESTHandler.doRequest", "failed to read response body")
	}

	// Check for error responses
	if resp.StatusCode >= 400 {
		var errResp map[string]interface{}
		if err := json.Unmarshal(respBody, &errResp); err == nil {
			errMsg := ""
			refusal := restRefusal{status: resp.StatusCode}
			if msg, ok := errResp["error"].(string); ok {
				errMsg = msg
				refusal.code = msg
			} else if msg, ok := errResp["message"].(string); ok {
				errMsg = msg
			}
			if detail, ok := errResp["error_description"].(string); ok && detail != "" {
				errMsg = errMsg + ": " + detail
			}

			switch {
			case resp.StatusCode == http.StatusNotFound:
				return nil, refusal, errors.NewNotFound("iamRESTHandler.doRequest", errMsg)
			case resp.StatusCode == http.StatusConflict:
				return nil, refusal, errors.NewAlreadyExists("iamRESTHandler.doRequest", errMsg)
			case resp.StatusCode == http.StatusBadRequest:
				return nil, refusal, errors.NewInvalidInput("iamRESTHandler.doRequest", errMsg)
			case resp.StatusCode == http.StatusUnauthorized:
				return nil, refusal, errors.NewUnauthorized("iamRESTHandler.doRequest", errMsg)
			case resp.StatusCode == http.StatusForbidden:
				return nil, refusal, errors.NewForbidden("iamRESTHandler.doRequest", errMsg)
			default:
				return nil, refusal, errors.NewInternal("iamRESTHandler.doRequest", errMsg)
			}
		}
		return nil, restRefusal{}, errors.NewInternal("iamRESTHandler.doRequest", "HTTP "+resp.Status)
	}

	// Handle no-content responses
	if resp.StatusCode == http.StatusNoContent || len(respBody) == 0 {
		return nil, restRefusal{}, nil
	}

	// Parse response
	var result interface{}
	if err := json.Unmarshal(respBody, &result); err != nil {
		// Try to return as raw string if not JSON
		return string(respBody), restRefusal{}, nil
	}

	return result, restRefusal{}, nil
}

// mapUserCreateRequest maps SDK CreateUserRequest fields to REST API fields.
// SDK sends: username, email, display_name, auth_methods, roles, metadata
// REST expects: email, username, name, auth_methods, lifecycle, roles, attributes, enabled
func mapUserCreateRequest(req map[string]interface{}) map[string]interface{} {
	if req == nil {
		return nil
	}
	body := make(map[string]interface{})

	// Map email
	if email := getString(req, "email"); email != "" {
		body["email"] = email
	}

	// Map username - the SDK may send email as username, but REST expects a different format
	// If username looks like an email, derive a valid username from it
	username := getString(req, "username")
	if username != "" {
		// Check if username contains invalid characters for the REST API
		// Valid: 3-64 alphanumeric characters, dash, or underscore
		// If it looks like an email, extract the local part before @
		if idx := strings.Index(username, "@"); idx > 0 {
			username = username[:idx]
		}
		// Replace any remaining dots with underscores
		username = strings.ReplaceAll(username, ".", "_")
		body["username"] = username
	}

	// Map display_name to name
	if displayName := getString(req, "display_name"); displayName != "" {
		body["name"] = displayName
	}

	// Map metadata to attributes
	if metadata, ok := req["metadata"].(map[string]interface{}); ok && len(metadata) > 0 {
		body["attributes"] = metadata
	}

	// Map roles (initial role IDs). The server validates the references
	// before creating the user, so they must not be dropped here.
	if roles, ok := req["roles"].([]interface{}); ok && len(roles) > 0 {
		body["roles"] = roles
	}

	// Map enabled (default to true if not specified)
	if enabled, ok := req["enabled"].(bool); ok {
		body["enabled"] = enabled
	} else {
		body["enabled"] = true
	}

	// Map lifecycle. Dropping it does not merely lose a field — the server
	// treats an omitted lifecycle as `pending` and mints an activation invite,
	// so a caller asking for `disabled` over REST would get a pending account
	// with a LIVE invite while the same call over gRPC or embedded created a
	// disabled one. Account state cannot depend on which wire carried the call.
	if lifecycle := getString(req, "lifecycle"); lifecycle != "" {
		body["lifecycle"] = lifecycle
	}

	// Map auth_methods (the credential kinds the account may present).
	if authMethods, ok := req["auth_methods"].([]interface{}); ok && len(authMethods) > 0 {
		body["auth_methods"] = authMethods
	}

	// Map invite_expiry_hours (lifetime of a pending user's activation invite).
	if hours, ok := req["invite_expiry_hours"].(float64); ok && hours > 0 {
		body["invite_expiry_hours"] = int(hours)
	}

	return body
}

// mapUserUpdateRequest maps SDK UpdateUserRequest fields to REST API fields.
func mapUserUpdateRequest(req map[string]interface{}) map[string]interface{} {
	if req == nil {
		return nil
	}
	body := make(map[string]interface{})

	// Map display_name to name
	if displayName := getString(req, "display_name"); displayName != "" {
		body["name"] = displayName
	}

	// Map metadata to attributes
	if metadata, ok := req["metadata"].(map[string]interface{}); ok && len(metadata) > 0 {
		body["attributes"] = metadata
	}

	// Map enabled
	if enabled, ok := req["enabled"].(bool); ok {
		body["enabled"] = enabled
	}

	// Map lifecycle and auth_methods, for the reason the create mapper gives:
	// an update that silently drops an account-state change answers 200 with
	// nothing changed.
	if lifecycle := getString(req, "lifecycle"); lifecycle != "" {
		body["lifecycle"] = lifecycle
	}
	// PRESENCE, not length: an explicitly empty list clears the restriction,
	// which the model defines as "no restriction". Dropping it on length made
	// that clear unreachable — the request succeeded and the restriction stayed.
	if authMethods, present := req["auth_methods"]; present && authMethods != nil {
		body["auth_methods"] = authMethods
	}

	return body
}

// mapAdminCreateAssignmentRequest maps SDK CreateAdminAssignmentRequest fields
// to REST API CreateAdminAssignmentOptions fields.
// SDK sends: user_id, tenant_id, admin_role (int scope), role_id (string role name),
//
//	permissions ([]string), granted_by, expires_at, metadata
//
// REST expects: user_id, admin_role (string), tenant_ids ([]string),
//
//	permissions ([]AdminPermission), granted_by, expires_at, metadata
func mapAdminCreateAssignmentRequest(req map[string]interface{}) map[string]interface{} {
	if req == nil {
		return nil
	}
	body := make(map[string]interface{})

	// Copy user_id directly.
	if userID := getString(req, "user_id"); userID != "" {
		body["user_id"] = userID
	}

	// Map role_id (SDK) -> admin_role (server).
	// The CLI passes the role name (e.g. "tenant_admin") as RoleID.
	// The server expects this as the admin_role string field.
	if roleID := getString(req, "role_id"); roleID != "" {
		body["admin_role"] = roleID
	}

	// Copy tenant_ids directly if present. Do NOT convert the singular
	// tenant_id field to tenant_ids: tenant_id is the CLI global context
	// flag (defaults to "default") and is semantically different from the
	// assignment's tenant scope (tenant_ids). This matches gRPC behavior
	// where tenant_ids is read separately from tenant_id.
	if tenantIDs, ok := req["tenant_ids"]; ok && tenantIDs != nil {
		body["tenant_ids"] = tenantIDs
	}

	// Copy permissions directly (AdminPermission is string-based).
	if perms, ok := req["permissions"]; ok && perms != nil {
		body["permissions"] = perms
	}

	// Copy granted_by directly.
	if grantedBy := getString(req, "granted_by"); grantedBy != "" {
		body["granted_by"] = grantedBy
	}

	// Copy expires_at, but skip zero time values that would cause
	// assignments to be created with an immediate expiration.
	if expiresAt, ok := req["expires_at"]; ok && expiresAt != nil && !isZeroTimeValue(expiresAt) {
		body["expires_at"] = expiresAt
	}

	// Copy the limits, which are already under the server's names.
	for _, field := range []string{"denied_permissions", "resource_scopes"} {
		if limits, ok := req[field]; ok && limits != nil {
			body[field] = limits
		}
	}

	// Copy metadata directly.
	if metadata, ok := req["metadata"]; ok && metadata != nil {
		body["metadata"] = metadata
	}

	return body
}

// isZeroTimeValue reports whether v is the JSON form of the zero time.Time,
// which is how the SDK encodes a time the caller did not set.
func isZeroTimeValue(v interface{}) bool {
	return v == "0001-01-01T00:00:00Z" || v == "0001-01-01T00:00:00.000Z"
}

// mapAppRegisterRequest maps SDK RegisterAppRequest fields to the format
// expected by the REST server. Converts GrantTypes from int enum values
// to string values (e.g., "authorization_code", "client_credentials").
func mapAppRegisterRequest(req map[string]interface{}) map[string]interface{} {
	if req == nil {
		return nil
	}
	body := make(map[string]interface{})

	// Copy simple fields directly
	for k, v := range req {
		if k == "grant_types" {
			body[k] = convertGrantTypes(v)
		} else if k == "resource_prefix" {
			body[k] = v
		} else {
			body[k] = v
		}
	}

	return body
}

// convertGrantTypes converts GrantType values from int enum to string.
// The SDK uses GrantType int enum (0=authorization_code, 1=client_credentials, etc.)
// but the REST server expects string values.
func convertGrantTypes(v interface{}) []string {
	grantTypeStrings := map[int]string{
		0: "authorization_code",
		1: "client_credentials",
		2: "refresh_token",
		3: "urn:ietf:params:oauth:grant-type:device_code",
		4: "implicit",
		5: "password",
	}

	switch gt := v.(type) {
	case []interface{}:
		result := make([]string, 0, len(gt))
		for _, item := range gt {
			switch val := item.(type) {
			case float64:
				if s, ok := grantTypeStrings[int(val)]; ok {
					result = append(result, s)
				}
			case string:
				result = append(result, val)
			}
		}
		return result
	case []string:
		return gt
	default:
		return nil
	}
}

// mapImpersonationRequest maps SDK ImpersonationRequest fields to the format
// expected by the REST server. Converts Duration from time.Duration (nanoseconds)
// to a string representation (e.g., "1h", "30m").
func mapImpersonationRequest(req map[string]interface{}) map[string]interface{} {
	if req == nil {
		return nil
	}
	body := make(map[string]interface{})

	// Copy fields, converting duration
	for k, v := range req {
		if k == "duration" {
			body[k] = convertDuration(v)
		} else {
			body[k] = v
		}
	}

	return body
}

// convertDuration converts a duration value from nanoseconds (as float64 from
// JSON unmarshal) to a human-readable duration string for the REST server.
func convertDuration(v interface{}) string {
	switch d := v.(type) {
	case float64:
		dur := time.Duration(int64(d))
		if dur <= 0 {
			return ""
		}
		return formatDuration(dur)
	case string:
		return d
	default:
		return ""
	}
}

// formatDuration formats a time.Duration into a compact string like "1h30m".
func formatDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	h := int(math.Floor(d.Hours()))
	m := int(math.Floor(d.Minutes())) % 60
	s := int(math.Floor(d.Seconds())) % 60

	if h > 0 && m > 0 {
		return fmt.Sprintf("%dh%dm", h, m)
	}
	if h > 0 {
		return fmt.Sprintf("%dh", h)
	}
	if m > 0 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%ds", s)
}

// mapProviderCreateRequest maps SDK CreateProviderOptions fields to the
// server's RegisterProviderOptions format.
// SDK field -> Server field:
//
//	provider_id -> id
//	issuer_url  -> issuer
func mapProviderCreateRequest(req map[string]interface{}) map[string]interface{} {
	if req == nil {
		return nil
	}
	body := make(map[string]interface{})

	for k, v := range req {
		switch k {
		case "provider_id":
			body["id"] = v
		case "issuer_url":
			body["issuer"] = v
		case "tenant_id":
			// Skip - already in URL path
		default:
			body[k] = v
		}
	}

	// Default enabled to true if not specified
	if _, ok := body["enabled"]; !ok {
		body["enabled"] = true
	}

	return body
}

// mapProviderUpdateRequest maps SDK UpdateProviderOptions fields to the
// server's UpdateProviderOptions format.
func mapProviderUpdateRequest(req map[string]interface{}) (map[string]interface{}, error) {
	if req == nil {
		return nil, nil
	}
	if _, ok := req["allowed_email_domains"]; ok {
		return nil, errProviderUpdateEmailDomains()
	}
	body := make(map[string]interface{})

	for k, v := range req {
		switch k {
		case "provider_id", "tenant_id":
			// Skip - already in URL path
		case "issuer_url":
			body["issuer"] = v
		default:
			body[k] = v
		}
	}

	return body, nil
}

// errProviderUpdateEmailDomains refuses a provider update naming
// allowed_email_domains: the REST provider endpoint cannot apply it.
func errProviderUpdateEmailDomains() error {
	return errors.NewInvalidInput("iamRESTHandler.handleFederationRequest",
		"allowed_email_domains cannot be updated through the REST provider endpoint")
}

// typedProviderUpdateNamesEmailDomains reports whether a typed update request
// carries an allowed_email_domains list; an empty non-nil list is dropped by
// toMap, so it is checked on the typed value. The request type answers
// through its NamesAllowedEmailDomains method (cli.UpdateProviderOptions has
// one), so this transport takes no dependency on the server's packages.
func typedProviderUpdateNamesEmailDomains(req interface{}) bool {
	type namesEmailDomains interface{ NamesAllowedEmailDomains() bool }
	if r, ok := req.(namesEmailDomains); ok {
		return r.NamesAllowedEmailDomains()
	}
	// A request passed by value is addressed so its pointer method answers.
	v := reflect.ValueOf(req)
	if v.IsValid() && v.Kind() == reflect.Struct {
		p := reflect.New(v.Type())
		p.Elem().Set(v)
		if r, ok := p.Interface().(namesEmailDomains); ok {
			return r.NamesAllowedEmailDomains()
		}
	}
	return false
}

// toMap converts a request to a map[string]interface{}.
func toMap(req interface{}) (map[string]interface{}, error) {
	if req == nil {
		return nil, nil
	}

	if m, ok := req.(map[string]interface{}); ok {
		return m, nil
	}

	// Marshal and unmarshal to get a map
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}

	return m, nil
}

// getString extracts a string value from a map.
func getString(m map[string]interface{}, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

// getMap extracts a nested map from a map.
func getMap(m map[string]interface{}, key string) map[string]interface{} {
	if m == nil {
		return nil
	}
	if v, ok := m[key].(map[string]interface{}); ok {
		return v
	}
	return nil
}

// mapTenantSettings converts SDK settings (map[string]string) to the typed
// struct format the REST server expects (int/bool fields instead of strings).
func mapTenantSettings(settings interface{}) map[string]interface{} {
	result := make(map[string]interface{})

	switch s := settings.(type) {
	case map[string]interface{}:
		for k, v := range s {
			result[k] = convertSettingValue(k, v)
		}
	case map[string]string:
		for k, v := range s {
			result[k] = convertSettingValue(k, v)
		}
	default:
		return nil
	}

	if len(result) == 0 {
		return nil
	}
	return result
}

// convertSettingValue converts a setting value from string to its expected
// typed form based on the setting key name.
func convertSettingValue(key string, val interface{}) interface{} {
	str, ok := val.(string)
	if !ok {
		return val
	}

	switch key {
	case "max_users":
		if n, err := strconv.Atoi(str); err == nil {
			return n
		}
	case "mfa_required":
		if b, err := strconv.ParseBool(str); err == nil {
			return b
		}
	}
	return str
}

// mapTenantCreateRequest maps SDK CreateTenantRequest fields to the format
// expected by the REST server. Handles display_name->name fallback and
// settings type conversion. max_users stays inside settings: the server's
// TenantSettings carries it (json "max_users") and engine-level user quotas
// are owned by qrdb's TenantServicer, not the BaaS TenantQuotas struct.
func mapTenantCreateRequest(req map[string]interface{}) map[string]interface{} {
	if req == nil {
		return nil
	}
	body := make(map[string]interface{})

	if id := getString(req, "id"); id != "" {
		body["id"] = id
	}

	// Use name; fall back to display_name if name is empty.
	name := getString(req, "name")
	if name == "" {
		name = getString(req, "display_name")
	}
	if name != "" {
		body["name"] = name
	}

	if settings, ok := req["settings"]; ok && settings != nil {
		if mapped := mapTenantSettings(settings); len(mapped) > 0 {
			body["settings"] = mapped
		}
	}

	// Engine provisioning knobs. They pass through verbatim under the keys the
	// SDK request marshals to and the REST server parses, so the body shape
	// matches what the embedded and gRPC transports send. Each is omitted when
	// unset, leaving an existing caller's body exactly as it was.
	if isolation := getString(req, "isolation_type"); isolation != "" {
		body["isolation_type"] = isolation
	}
	if quotas, ok := req["engine_quotas"]; ok && quotas != nil {
		body["engine_quotas"] = quotas
	}
	if entitlements, ok := req["engine_entitlements"]; ok && entitlements != nil {
		body["engine_entitlements"] = entitlements
	}

	return body
}

// mapTenantUpdateRequest maps SDK UpdateTenantRequest fields to the format
// expected by the REST server. Maps display_name to name and converts
// settings from string values to typed values. max_users stays inside
// settings for the same reason as mapTenantCreateRequest.
func mapTenantUpdateRequest(req map[string]interface{}) map[string]interface{} {
	if req == nil {
		return nil
	}
	body := make(map[string]interface{})

	// display_name is the tenant's display name, not its name: the server
	// stores it in the tenant settings and leaves the name alone (#1518).
	if displayName := getString(req, "display_name"); displayName != "" {
		body["display_name"] = displayName
	}
	if name := getString(req, "name"); name != "" {
		body["name"] = name
	}

	if settings, ok := req["settings"]; ok && settings != nil {
		if mapped := mapTenantSettings(settings); len(mapped) > 0 {
			body["settings"] = mapped
		}
	}

	return body
}

// mapServerPolicyToSDK converts a server-format policy response (with apiVersion,
// kind, metadata, spec) to the SDK's flat format (with name, tenant_id, rules).
func mapServerPolicyToSDK(resp interface{}) interface{} {
	policyMap, ok := resp.(map[string]interface{})
	if !ok {
		return resp
	}

	// Check if this is a server-format policy (has apiVersion or metadata)
	_, hasAPIVersion := policyMap["apiVersion"]
	_, hasMetadata := policyMap["metadata"]
	if !hasAPIVersion && !hasMetadata {
		return resp
	}

	// An absent spec.enabled means enabled; only an explicit false disables.
	result := map[string]interface{}{"enabled": true}

	// Extract metadata fields
	if metadata, ok := policyMap["metadata"].(map[string]interface{}); ok {
		if name, ok := metadata["name"].(string); ok {
			result["name"] = name
		}
		if tenant, ok := metadata["tenant"].(string); ok {
			result["tenant_id"] = tenant
		}
		if desc, ok := metadata["description"].(string); ok {
			result["description"] = desc
		}
		if labels, ok := metadata["labels"]; ok {
			result["labels"] = labels
		}
		if priority, ok := metadata["priority"]; ok {
			result["priority"] = priority
		}
		if createdAt, ok := metadata["created_at"]; ok {
			result["created_at"] = createdAt
		} else if createdAt, ok := metadata["created"]; ok {
			result["created_at"] = createdAt
		}
		if updatedAt, ok := metadata["updated_at"]; ok {
			result["updated_at"] = updatedAt
		} else if updatedAt, ok := metadata["updated"]; ok {
			result["updated_at"] = updatedAt
		}
	}

	// Extract spec fields
	if spec, ok := policyMap["spec"].(map[string]interface{}); ok {
		if rules, ok := spec["rules"]; ok {
			rules = transformServerRulesToSDK(rules)
			result["rules"] = rules
		}
		if targets, ok := spec["targets"]; ok {
			result["targets"] = targets
		}
		if conditions, ok := spec["conditions"]; ok {
			result["conditions"] = conditions
		}
		if effect, ok := spec["effect"]; ok {
			result["effect"] = sdkEffect(effect)
		}
		if enabled, ok := spec["enabled"]; ok {
			result["enabled"] = enabled
		}
	}

	policyloaderror.Copy(policyMap, result)

	return result
}

// mapServerPolicyListToSDK converts a list of server-format policies to SDK format.
// The REST server returns {"policies": [...], "limit": N, "offset": N}.

// transformServerRulesToSDK converts server-format rules (actions/resources as
// string arrays, subjects as struct) to SDK format (ActionMatcher/ResourceMatcher
// arrays, SubjectMatcher arrays).
func transformServerRulesToSDK(rulesRaw interface{}) interface{} {
	rulesArr, ok := rulesRaw.([]interface{})
	if !ok {
		return rulesRaw
	}
	for _, ruleRaw := range rulesArr {
		ruleMap, ok := ruleRaw.(map[string]interface{})
		if !ok {
			continue
		}
		// The server names the effect ("allow"/"deny"); the SDK's Rule
		// decodes it as its integer Effect, so a string here would fail the
		// whole rules decode and drop every rule.
		if effect, ok := ruleMap["effect"]; ok {
			ruleMap["effect"] = sdkEffect(effect)
		}
		// Convert actions from []string to []ActionMatcher
		if actions, ok := ruleMap["actions"].([]interface{}); ok {
			matchers := make([]interface{}, 0, len(actions))
			for _, a := range actions {
				if s, ok := a.(string); ok {
					matchers = append(matchers, map[string]interface{}{"pattern": s})
				}
			}
			ruleMap["actions"] = matchers
		}
		// Convert resources from []string to []ResourceMatcher
		if resources, ok := ruleMap["resources"].([]interface{}); ok {
			matchers := make([]interface{}, 0, len(resources))
			for _, r := range resources {
				if s, ok := r.(string); ok {
					matchers = append(matchers, map[string]interface{}{"pattern": s})
				}
			}
			ruleMap["resources"] = matchers
		}
		// Convert subjects from SubjectSelector (struct) to []SubjectMatcher (array)
		if subjects, ok := ruleMap["subjects"].(map[string]interface{}); ok {
			var subjectMatchers []interface{}
			// Convert authenticated flag to a matcher
			if auth, ok := subjects["authenticated"].(bool); ok && auth {
				subjectMatchers = append(subjectMatchers, map[string]interface{}{
					"type": "authenticated",
				})
			}
			// Convert user IDs
			if users, ok := subjects["users"].([]interface{}); ok {
				for _, u := range users {
					if s, ok := u.(string); ok {
						subjectMatchers = append(subjectMatchers, map[string]interface{}{
							"type": "user", "id": s,
						})
					}
				}
			}
			if len(subjectMatchers) > 0 {
				ruleMap["subjects"] = subjectMatchers
			}
		}
	}
	return rulesArr
}

// sdkEffect converts a server policy or rule effect ("allow" or "deny", in
// any case) to the SDK's integer Effect. A value that is not a string is
// returned unchanged: it is already the SDK's form.
func sdkEffect(effect interface{}) interface{} {
	s, ok := effect.(string)
	if !ok {
		return effect
	}
	if strings.EqualFold(s, "allow") {
		return int(iam.EffectAllow)
	}
	return int(iam.EffectDeny)
}
func mapServerPolicyListToSDK(resp interface{}) interface{} {
	respMap, ok := resp.(map[string]interface{})
	if !ok {
		return resp
	}

	policies, ok := respMap["policies"]
	if !ok {
		return resp
	}

	policiesArr, ok := policies.([]interface{})
	if !ok {
		return resp
	}

	mapped := make([]interface{}, len(policiesArr))
	for i, p := range policiesArr {
		mapped[i] = mapServerPolicyToSDK(p)
	}

	result := make(map[string]interface{})
	result["policies"] = mapped
	if total, ok := respMap["total"]; ok {
		result["total_count"] = total
	}

	return result
}

// defaultPolicyPageSize is the page a policy listing asks for when the
// request names no limit, the server's own default.
const defaultPolicyPageSize = 100

// maxPolicyPageSize keeps a page and its lookahead row within the server's
// 1000-row cap.
const maxPolicyPageSize = 999

// policyListWindow reads the policy list request's limit and cursor. The
// cursor is the decimal offset a previous page returned as next_cursor;
// empty is the first page.
func policyListWindow(request map[string]interface{}) (limit, offset int, err error) {
	limit = defaultPolicyPageSize
	if n, ok := policyListInt(request["limit"]); ok && n > 0 {
		limit = n
	}
	if limit > maxPolicyPageSize {
		limit = maxPolicyPageSize
	}
	if cursor := getString(request, "cursor"); cursor != "" {
		n, convErr := strconv.Atoi(cursor)
		if convErr != nil || n < 0 {
			return 0, 0, errors.NewInvalidInput("iamRESTHandler.handlePolicyRequest", "invalid cursor")
		}
		offset = n
	}
	return limit, offset, nil
}

// policyListInt reads a numeric request field however the request map
// carries it.
func policyListInt(v interface{}) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	default:
		return 0, false
	}
}

// pagePolicyList trims the lookahead row from a mapped policy listing and
// records whether another page follows and the cursor that reaches it.
func pagePolicyList(mapped interface{}, limit, offset int) interface{} {
	result, ok := mapped.(map[string]interface{})
	if !ok {
		return mapped
	}
	policies, _ := result["policies"].([]interface{})
	hasMore := len(policies) > limit
	if hasMore {
		result["policies"] = policies[:limit]
		result["next_cursor"] = strconv.Itoa(offset + limit)
	}
	result["has_more"] = hasMore
	return result
}

// extractProvidersFromResponse extracts the providers array from the REST
// response wrapper {"providers": [...], "limit": N, "offset": N}.
func extractProvidersFromResponse(resp interface{}) interface{} {
	respMap, ok := resp.(map[string]interface{})
	if !ok {
		return resp
	}
	if providers, ok := respMap["providers"]; ok {
		return providers
	}
	return resp
}

// extractIdentitiesFromResponse extracts the identities array from the REST
// response wrapper {"identities": [...], "limit": N, "offset": N}.
func extractIdentitiesFromResponse(resp interface{}) interface{} {
	respMap, ok := resp.(map[string]interface{})
	if !ok {
		return resp
	}
	if identities, ok := respMap["identities"]; ok {
		return identities
	}
	return resp
}

// mapExportRequestBody converts SDK ExportRequest fields to the REST server format.
// Converts the format field from SDK int enum to the server string value and
// adds the requested_by field (defaulting to user_id).
func mapExportRequestBody(body map[string]interface{}, userID string) map[string]interface{} {
	if body == nil {
		return nil
	}
	result := make(map[string]interface{}, len(body))
	for k, v := range body {
		result[k] = v
	}

	// Convert format from int enum to string.
	// SDK ExportFormat: 0=json, 1=csv, 2=xml
	exportFormatStrings := map[int]string{
		0: "json",
		1: "csv",
		2: "xml",
	}
	if formatVal, ok := result["format"]; ok {
		switch f := formatVal.(type) {
		case float64:
			if s, found := exportFormatStrings[int(f)]; found {
				result["format"] = s
			}
		case int:
			if s, found := exportFormatStrings[f]; found {
				result["format"] = s
			}
		}
	}

	// Add requested_by if not present (default to user_id).
	if _, ok := result["requested_by"]; !ok {
		result["requested_by"] = userID
	}

	// Remove fields that are in the URL path, not the body.
	delete(result, "tenant_id")
	delete(result, "user_id")

	return result
}
