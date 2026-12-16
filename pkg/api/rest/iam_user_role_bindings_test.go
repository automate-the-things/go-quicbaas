//go:build rest

package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// setupRoleBindingTest seeds tenant1 with roles admin and viewer, tenant2 with
// role admin, and user 11 in tenant1 holding no binding.
func setupRoleBindingTest(t *testing.T) (*Server, *iam.MemoryStorage, *IAMHandler) {
	t.Helper()
	server, _, memStorage, handler, cleanup := setupIAMTestServer(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	_ = memStorage.CreateTenant(ctx, &iam.Tenant{ID: "tenant1", Name: "Tenant 1"})
	_ = memStorage.CreateTenant(ctx, &iam.Tenant{ID: "tenant2", Name: "Tenant 2"})
	require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "admin", TenantID: "tenant1", Name: "Admin"}))
	require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "viewer", TenantID: "tenant1", Name: "Viewer"}))
	require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "admin", TenantID: "tenant2", Name: "Admin"}))
	require.NoError(t, memStorage.CreateUser(ctx, &iam.User{ID: 11, TenantID: "tenant1", Email: "user1@example.com", Name: "User 1"}))
	return server, memStorage, handler
}

func storedRoleBindings(t *testing.T, memStorage *iam.MemoryStorage) []qrdbsdk.RoleBinding {
	t.Helper()
	u, err := memStorage.GetUser(context.Background(), "tenant1", 11)
	require.NoError(t, err)
	return u.RoleBindings
}

func roleBindingListRequest(server *Server, userID string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/tenant1/users/"+userID+"/role-bindings", nil)
	return withRoleAssignCaller(server, withChiParams(req, map[string]string{"tenant_id": "tenant1", "user_id": userID}))
}

func roleBindingAddRequest(server *Server, userID, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/tenant1/users/"+userID+"/role-bindings", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	return withRoleAssignCaller(server, withChiParams(req, map[string]string{"tenant_id": "tenant1", "user_id": userID}))
}

func roleBindingRemoveRequest(server *Server, userID, role, query string) *http.Request {
	target := "/api/v1/tenants/tenant1/users/" + userID + "/role-bindings/" + role
	if query != "" {
		target += "?" + query
	}
	req := httptest.NewRequest(http.MethodDelete, target, nil)
	return withRoleAssignCaller(server, withChiParams(req, map[string]string{"tenant_id": "tenant1", "user_id": userID, "role": role}))
}

func listRoleBindings(t *testing.T, server *Server, handler *IAMHandler) []qrdbsdk.RoleBinding {
	t.Helper()
	w := httptest.NewRecorder()
	handler.ListUserRoleBindings(w, roleBindingListRequest(server, "11"))
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var resp struct {
		RoleBindings []qrdbsdk.RoleBinding `json:"role_bindings"`
	}
	raw := map[string]json.RawMessage{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	require.Contains(t, raw, "role_bindings")
	require.NotEqual(t, "null", string(raw["role_bindings"]), "an empty list is [], not null")
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp.RoleBindings
}

func TestIAMUserRoleBindings_ListAddRemove(t *testing.T) {
	server, memStorage, handler := setupRoleBindingTest(t)

	assert.Empty(t, listRoleBindings(t, server, handler))

	w := httptest.NewRecorder()
	handler.AddUserRoleBinding(w, roleBindingAddRequest(server, "11", `{"role_id":"admin"}`))
	require.Equal(t, http.StatusNoContent, w.Code, "body: %s", w.Body.String())

	w = httptest.NewRecorder()
	handler.AddUserRoleBinding(w, roleBindingAddRequest(server, "11", `{"role_id":"viewer","binding_tenant_id":"tenant1"}`))
	require.Equal(t, http.StatusNoContent, w.Code, "body: %s", w.Body.String())

	want := []qrdbsdk.RoleBinding{{RoleID: "admin", TenantID: "tenant1"}, {RoleID: "viewer", TenantID: "tenant1"}}
	assert.Equal(t, want, listRoleBindings(t, server, handler))
	assert.Equal(t, want, storedRoleBindings(t, memStorage))

	w = httptest.NewRecorder()
	handler.RemoveUserRoleBinding(w, roleBindingRemoveRequest(server, "11", "admin", ""))
	require.Equal(t, http.StatusNoContent, w.Code, "body: %s", w.Body.String())

	w = httptest.NewRecorder()
	handler.RemoveUserRoleBinding(w, roleBindingRemoveRequest(server, "11", "viewer", "binding_tenant_id=tenant1"))
	require.Equal(t, http.StatusNoContent, w.Code, "body: %s", w.Body.String())

	assert.Empty(t, listRoleBindings(t, server, handler))
}

func TestIAMUserRoleBindings_DuplicateAddConflicts(t *testing.T) {
	server, memStorage, handler := setupRoleBindingTest(t)

	w := httptest.NewRecorder()
	handler.AddUserRoleBinding(w, roleBindingAddRequest(server, "11", `{"role_id":"admin"}`))
	require.Equal(t, http.StatusNoContent, w.Code, "body: %s", w.Body.String())

	w = httptest.NewRecorder()
	handler.AddUserRoleBinding(w, roleBindingAddRequest(server, "11", `{"role_id":"admin"}`))
	assert.Equal(t, http.StatusConflict, w.Code, "body: %s", w.Body.String())
	assert.Len(t, storedRoleBindings(t, memStorage), 1)
}

func TestIAMUserRoleBindings_AbsentRemoveNotFound(t *testing.T) {
	server, _, handler := setupRoleBindingTest(t)

	w := httptest.NewRecorder()
	handler.RemoveUserRoleBinding(w, roleBindingRemoveRequest(server, "11", "admin", ""))
	assert.Equal(t, http.StatusNotFound, w.Code, "body: %s", w.Body.String())
}

func TestIAMUserRoleBindings_AddRefusals(t *testing.T) {
	cases := []struct {
		name   string
		userID string
		body   string
		code   int
	}{
		{"unknown role", "11", `{"role_id":"ghost"}`, http.StatusNotFound},
		{"role_id required", "11", `{}`, http.StatusBadRequest},
		{"invalid JSON", "11", `{`, http.StatusBadRequest},
		{"non-numeric user", "abc", `{"role_id":"admin"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, memStorage, handler := setupRoleBindingTest(t)
			w := httptest.NewRecorder()
			handler.AddUserRoleBinding(w, roleBindingAddRequest(server, tc.userID, tc.body))
			assert.Equal(t, tc.code, w.Code, "body: %s", w.Body.String())
			assert.Empty(t, storedRoleBindings(t, memStorage))
		})
	}
}

// TestIAMUserRoleBindings_BindingTenantPassedThrough proves the handler
// passes a binding tenant other than the URL's to the store, where go-qrdb
// decides whether the user may hold it, so a stored cross-tenant binding
// can be listed and removed.
func TestIAMUserRoleBindings_CrossTenantBindingRefused(t *testing.T) {
	server, memStorage, handler := setupRoleBindingTest(t)

	// A caller holding roles:assign in tenant1 cannot bind into tenant2,
	// whether or not the role exists there: both answer 403, so the refusal
	// reveals nothing about tenant2's roles.
	for _, body := range []string{
		`{"role_id":"admin","binding_tenant_id":"tenant2"}`,
		`{"role_id":"no-such-role","binding_tenant_id":"tenant2"}`,
	} {
		w := httptest.NewRecorder()
		handler.AddUserRoleBinding(w, roleBindingAddRequest(server, "11", body))
		assert.Equal(t, http.StatusForbidden, w.Code, "%s: %s", body, w.Body.String())
	}
	assert.Empty(t, storedRoleBindings(t, memStorage))

	w := httptest.NewRecorder()
	handler.RemoveUserRoleBinding(w, roleBindingRemoveRequest(server, "11", "admin", "binding_tenant_id=tenant2"))
	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
}

func TestIAMUserRoleBindings_AddBodyTooLarge(t *testing.T) {
	server, memStorage, handler := setupRoleBindingTest(t)

	body := `{"role_id":"admin","pad":"` + strings.Repeat("x", userRoleBindingMaxBody) + `"}`
	w := httptest.NewRecorder()
	handler.AddUserRoleBinding(w, roleBindingAddRequest(server, "11", body))
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code, "body: %s", w.Body.String())
	assert.Empty(t, storedRoleBindings(t, memStorage))
}

// TestIAMUserRoleBindings_EscapedRoleIDRoundTrip proves a role ID the SDK
// path-escapes on DELETE is decoded exactly once by the router and handler:
// an added binding is removed through its escaped path.
func TestIAMUserRoleBindings_EscapedRoleIDRoundTrip(t *testing.T) {
	server, memStorage, handler := setupRoleBindingTest(t)
	router := chi.NewRouter()
	const base = "/api/v1/tenants/{tenant_id}/users/{user_id}/role-bindings"
	router.Post(base, func(w http.ResponseWriter, r *http.Request) {
		handler.AddUserRoleBinding(w, withRoleAssignCaller(server, r))
	})
	router.Delete(base+"/{role}", func(w http.ResponseWriter, r *http.Request) {
		handler.RemoveUserRoleBinding(w, withRoleAssignCaller(server, r))
	})

	for _, roleID := range []string{"r/1", "p%1", "r 1"} {
		t.Run(roleID, func(t *testing.T) {
			require.NoError(t, memStorage.CreateRole(context.Background(), &iam.Role{ID: roleID, TenantID: "tenant1", Name: roleID}))
			body, err := json.Marshal(map[string]string{"role_id": roleID})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/tenant1/users/11/role-bindings", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusNoContent, w.Code, "add: %s", w.Body.String())
			require.Equal(t, []qrdbsdk.RoleBinding{{RoleID: roleID, TenantID: "tenant1"}}, storedRoleBindings(t, memStorage))

			req = httptest.NewRequest(http.MethodDelete, "/api/v1/tenants/tenant1/users/11/role-bindings/"+url.PathEscape(roleID), nil)
			w = httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusNoContent, w.Code, "remove: %s", w.Body.String())
			assert.Empty(t, storedRoleBindings(t, memStorage))
		})
	}
}

func TestIAMUserRoleBindings_NonNumericUser(t *testing.T) {
	server, _, handler := setupRoleBindingTest(t)

	w := httptest.NewRecorder()
	handler.ListUserRoleBindings(w, roleBindingListRequest(server, "abc"))
	assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())

	w = httptest.NewRecorder()
	handler.RemoveUserRoleBinding(w, roleBindingRemoveRequest(server, "abc", "admin", ""))
	assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
}

func TestIAMUserRoleBindings_RolesAssignDeniedWritesNothing(t *testing.T) {
	server, memStorage, handler := setupRoleBindingTest(t)

	req := roleBindingAddRequest(server, "11", `{"role_id":"admin"}`)
	authz := &roleAssignAuthorizer{}
	server.SetBarrierScopeAuthorizer(authz)
	w := httptest.NewRecorder()
	handler.AddUserRoleBinding(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assert.Empty(t, storedRoleBindings(t, memStorage))
}

func TestIAMUserRoleBindings_StoredCallerRecheckDeniesRemove(t *testing.T) {
	server, memStorage, handler := setupRoleBindingTest(t)

	w := httptest.NewRecorder()
	handler.AddUserRoleBinding(w, roleBindingAddRequest(server, "11", `{"role_id":"admin"}`))
	require.Equal(t, http.StatusNoContent, w.Code, "body: %s", w.Body.String())

	req := roleBindingRemoveRequest(server, "11", "admin", "")
	server.SetBarrierScopeAuthorizer(&scopeAuthorizerStub{err: &ForbiddenError{Reason: "role grant revoked"}})
	w = httptest.NewRecorder()
	handler.RemoveUserRoleBinding(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assert.Len(t, storedRoleBindings(t, memStorage), 1)
}
