//go:build rest

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/iamtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// roleAssignFixture is an IAMHandler over a real in-memory identity store
// holding tenant "acme", its Admin role and one user, with a scope
// authorizer whose decision the test sets.
type roleAssignFixture struct {
	handler  *IAMHandler
	identity *iam.IdentityStore
	authz    *scopeAuthorizerStub
	user     *iam.User
}

const roleAssignAdminRole = "acme-admin"

func newRoleAssignFixture(t *testing.T, deny bool) *roleAssignFixture {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)

	ctx := context.Background()
	mem := iam.NewMemoryStorage()
	tenants := iam.NewDefaultTenantManager(mem)
	_, err = tenants.CreateTenant(ctx, iam.CreateTenantOptions{ID: "acme", Name: "Acme"})
	require.NoError(t, err)
	identity := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: mem, RoleStorage: mem, Tenants: tenants})
	_, err = identity.CreateRole(ctx, "acme", iam.CreateRoleOptions{ID: roleAssignAdminRole, Name: "Admin"})
	require.NoError(t, err)
	user, err := identity.CreateUser(ctx, "acme", iam.CreateUserOptions{Email: "mallory@acme.com", Username: "mallory"})
	require.NoError(t, err)

	mock := testutil.NewMockQuicBaaS()
	mock.InviteStoreOverride = iamtest.NewMemoryInviteStore()
	cfg := DefaultConfig()
	cfg.Address = ":0"
	server, err := NewServer(&rollbackTestService{MockQuicBaaS: mock, identity: identity}, cfg, log)
	require.NoError(t, err)
	t.Cleanup(func() { server.Close() })

	authz := &scopeAuthorizerStub{}
	if deny {
		authz.err = &ForbiddenError{Reason: "roles:assign denied"}
	}
	server.SetBarrierScopeAuthorizer(authz)
	return &roleAssignFixture{handler: &IAMHandler{server: server}, identity: identity, authz: authz, user: user}
}

// request builds an authenticated request for the acme tenant.
func (f *roleAssignFixture) request(method, body string, params map[string]string) *http.Request {
	rctx := chi.NewRouteContext()
	for k, v := range params {
		rctx.URLParams.Add(k, v)
	}
	req := httptest.NewRequest(method, "/api/v1/tenants/acme/users/", strings.NewReader(body))
	ctx := qrdbsdk.WithIdentity(req.Context(), &qrdbsdk.Identity{Subject: "mallory", TenantID: "acme"})
	req = req.WithContext(callerRouteContext(ctx, rctx))
	req.Header.Set("Content-Type", "application/json")
	return req
}

// asRoleAssigner authenticates req as a caller the handler's authorizer
// grants roles:assign, for tests whose subject is not that check.
func asRoleAssigner(h *IAMHandler, req *http.Request) *http.Request {
	h.server.SetBarrierScopeAuthorizer(&scopeAuthorizerStub{})
	ctx := qrdbsdk.WithIdentity(req.Context(), &qrdbsdk.Identity{Subject: "admin", TenantID: "tenant1"})
	return req.WithContext(ctx)
}

func (f *roleAssignFixture) updateUser(body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.handler.UpdateUser(w, f.request(http.MethodPut, body,
		map[string]string{"tenant_id": "acme", "user_id": strconv.FormatUint(f.user.ID, 10)}))
	return w
}

func (f *roleAssignFixture) createUser(body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.handler.CreateUser(w, f.request(http.MethodPost, body, map[string]string{"tenant_id": "acme"}))
	return w
}

func (f *roleAssignFixture) storedRoles(t *testing.T) []string {
	t.Helper()
	user, err := f.identity.GetUser(context.Background(), "acme", f.user.ID)
	require.NoError(t, err)
	return user.Roles
}

func TestUpdateUser_RolesWithoutRolesAssignIsForbidden(t *testing.T) {
	f := newRoleAssignFixture(t, true)

	w := f.updateUser(`{"roles":["` + roleAssignAdminRole + `"]}`)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Empty(t, f.storedRoles(t), "a caller without roles:assign gave itself the Admin role")
	decisions := f.authz.made()
	require.Len(t, decisions, 1)
	assert.Equal(t, scopeDecision{tenant: "acme", resource: "roles", action: "assign"}, decisions[0])
}

// TestUpdateUser_UnchangedRolesWithoutRolesAssignIsForbidden pins that
// resending the roles the user holds now still needs roles:assign. An exemption decided on an earlier read would forward the
// roles to UpdateUser, so an administrator's revocation landing between that
// read and the write would be undone without roles:assign ever being held.
func TestUpdateUser_UnchangedRolesWithoutRolesAssignIsForbidden(t *testing.T) {
	f := newRoleAssignFixture(t, true)
	require.NoError(t, f.identity.AssignRole(context.Background(), "acme", f.user.ID, roleAssignAdminRole))

	w := f.updateUser(`{"roles":["` + roleAssignAdminRole + `"]}`)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	decisions := f.authz.made()
	require.Len(t, decisions, 1)
	assert.Equal(t, scopeDecision{tenant: "acme", resource: "roles", action: "assign"}, decisions[0])
}

func TestCreateUser_RolesWithoutRolesAssignIsForbidden(t *testing.T) {
	f := newRoleAssignFixture(t, true)

	w := f.createUser(`{"email":"eve@acme.com","username":"eve","roles":["` + roleAssignAdminRole + `"]}`)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	_, err := f.identity.GetUserByEmail(context.Background(), "acme", "eve@acme.com")
	assert.Error(t, err, "a caller without roles:assign created a user holding the Admin role")
}

// Attributes feed ABAC, so writing them is as much an assignment as writing
// roles: an update carrying only attributes asks roles:assign.
func TestUpdateUser_AttributesWithoutRolesAssignIsForbidden(t *testing.T) {
	f := newRoleAssignFixture(t, true)
	before, err := f.identity.GetUser(context.Background(), "acme", f.user.ID)
	require.NoError(t, err)

	w := f.updateUser(`{"attributes":{"clearance":"top"}}`)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	after, err := f.identity.GetUser(context.Background(), "acme", f.user.ID)
	require.NoError(t, err)
	assert.Equal(t, before, after, "a caller without roles:assign wrote the user's attributes")
	decisions := f.authz.made()
	require.Len(t, decisions, 1)
	assert.Equal(t, scopeDecision{tenant: "acme", resource: "roles", action: "assign"}, decisions[0])
}

func TestCreateUser_AttributesWithoutRolesAssignIsForbidden(t *testing.T) {
	f := newRoleAssignFixture(t, true)

	w := f.createUser(`{"email":"eve@acme.com","username":"eve","attributes":{"clearance":"top"}}`)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	_, err := f.identity.GetUserByEmail(context.Background(), "acme", "eve@acme.com")
	assert.Error(t, err, "a caller without roles:assign created a user carrying attributes")
	decisions := f.authz.made()
	require.Len(t, decisions, 1)
	assert.Equal(t, scopeDecision{tenant: "acme", resource: "roles", action: "assign"}, decisions[0])
}

// Enabling or disabling an account through UpdateUser asks users:enable or
// users:disable, as gRPC and the approve and reject routes do.
func TestUpdateUser_LifecycleChangeWithoutPermissionIsForbidden(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		action string
	}{
		{name: "enabled true", body: `{"enabled":true}`, action: "enable"},
		{name: "lifecycle active", body: `{"lifecycle":"active"}`, action: "enable"},
		{name: "enabled false", body: `{"enabled":false}`, action: "disable"},
		{name: "lifecycle suspended", body: `{"lifecycle":"suspended"}`, action: "disable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRoleAssignFixture(t, true)
			before, err := f.identity.GetUser(context.Background(), "acme", f.user.ID)
			require.NoError(t, err)

			w := f.updateUser(tc.body)

			assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
			after, err := f.identity.GetUser(context.Background(), "acme", f.user.ID)
			require.NoError(t, err)
			assert.Equal(t, before, after, "a caller without users:%s changed the account's state", tc.action)
			decisions := f.authz.made()
			require.Len(t, decisions, 1)
			assert.Equal(t, scopeDecision{tenant: "acme", resource: "users", action: tc.action}, decisions[0])
		})
	}
}

func TestUserRoles_UnwiredAuthorizerIsUnavailable(t *testing.T) {
	f := newRoleAssignFixture(t, false)
	f.handler.server.SetBarrierScopeAuthorizer(nil)

	w := f.updateUser(`{"roles":["` + roleAssignAdminRole + `"]}`)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.Empty(t, f.storedRoles(t))
}

// TestUserRoles_UnavailableAuthorizerIsNotADenial pins that an authorizer
// that cannot decide answers 503 and a denial answers 403; the update runs
// in neither case.
func TestUserRoles_UnavailableAuthorizerIsNotADenial(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code int
	}{
		{name: "unavailable", err: &BarrierScopeAuthorizerUnavailableError{Reason: "not ready"}, code: http.StatusServiceUnavailable},
		{name: "denied", err: &qrdbsdk.PermissionDeniedError{}, code: http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRoleAssignFixture(t, false)
			f.authz.err = tc.err

			w := f.updateUser(`{"roles":["` + roleAssignAdminRole + `"]}`)

			assert.Equal(t, tc.code, w.Code, w.Body.String())
			assert.Empty(t, f.storedRoles(t), "the update ran without a decision")
		})
	}
}

// unassignDeniedAuthorizer records every decision in its stub and refuses
// roles:unassign only, like a caller that holds roles:assign and not
// roles:unassign.
type unassignDeniedAuthorizer struct{ *scopeAuthorizerStub }

func (a unassignDeniedAuthorizer) Authorize(ctx context.Context, id *qrdbsdk.Identity, resource, action string) error {
	_ = a.scopeAuthorizerStub.Authorize(ctx, id, resource, action)
	if resource == roleAssignmentResource && action == roleUnassignmentAction {
		return &ForbiddenError{Reason: "roles:unassign denied"}
	}
	return nil
}

// TestUpdateUser_RoleListWithoutRolesUnassignIsForbidden: an update's role
// list replaces the user's roles, so it can remove roles and needs
// roles:unassign besides roles:assign. An empty list removes every role and is
// refused the same way.
func TestUpdateUser_RoleListWithoutRolesUnassignIsForbidden(t *testing.T) {
	for name, body := range map[string]string{
		"role list":  `{"roles":["` + roleAssignAdminRole + `"]}`,
		"empty list": `{"roles":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newRoleAssignFixture(t, false)
			f.handler.server.SetBarrierScopeAuthorizer(unassignDeniedAuthorizer{f.authz})

			w := f.updateUser(body)

			assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
			assert.Empty(t, f.storedRoles(t))
			assert.Equal(t, []scopeDecision{
				{tenant: "acme", resource: "roles", action: "assign"},
				{tenant: "acme", resource: "roles", action: "unassign"},
			}, f.authz.made())
		})
	}
}

func TestUserRoles_WithRolesAssignSucceeds(t *testing.T) {
	f := newRoleAssignFixture(t, false)

	w := f.updateUser(`{"roles":["` + roleAssignAdminRole + `"]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []string{roleAssignAdminRole}, f.storedRoles(t))

	w = f.createUser(`{"email":"eve@acme.com","username":"eve","roles":["` + roleAssignAdminRole + `"]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	created, err := f.identity.GetUserByEmail(context.Background(), "acme", "eve@acme.com")
	require.NoError(t, err)
	assert.Equal(t, []string{roleAssignAdminRole}, created.Roles)
}

func TestUpdateUser_WithoutRolesNeedsNoRolesAssign(t *testing.T) {
	f := newRoleAssignFixture(t, true)

	w := f.updateUser(`{"name":"Mallory"}`)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, f.authz.made(), "an update that assigns no role consulted roles:assign")
}

// TestCreateUser_WithoutRolesNeedsNoRolesAssign pins that a create that
// carries no roles needs only the route's users:create: the roles:assign
// authorizer is never consulted, even when it would deny.
func TestCreateUser_WithoutRolesNeedsNoRolesAssign(t *testing.T) {
	f := newRoleAssignFixture(t, true)

	// A create that names no role is refused for the missing role (400),
	// never for a missing roles:assign grant (403): the role check runs
	// before any authorization and writes nothing.
	w := f.createUser(`{"email":"eve@acme.com","username":"eve"}`)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "at least one role is required")
	_, err := f.identity.GetUserByEmail(context.Background(), "acme", "eve@acme.com")
	assert.Error(t, err, "a create that names no role wrote a user")
	assert.Empty(t, f.authz.made(), "a create that assigns no role consulted roles:assign")
}

// createVictim stores a second user in acme for the cross-user tests; the
// fixture's caller, mallory, is not them.
func (f *roleAssignFixture) createVictim(t *testing.T) *iam.User {
	t.Helper()
	victim, err := f.identity.CreateUser(context.Background(), "acme",
		iam.CreateUserOptions{Email: "victim@acme.com", Username: "victim", AuthMethods: []string{"piv"}})
	require.NoError(t, err)
	return victim
}

// updateUserID updates userID as mallory, authenticated by user ID, so the
// self-or-tenant-admin check can tell self from another user.
func (f *roleAssignFixture) updateUserID(userID uint64, body string) *httptest.ResponseRecorder {
	req := f.request(http.MethodPut, body,
		map[string]string{"tenant_id": "acme", "user_id": strconv.FormatUint(userID, 10)})
	ctx := auth.SubjectIntoContext(req.Context(), interfaces.Subject{
		ID:            "mallory",
		Authenticated: true,
		UserID:        f.user.ID,
		IDKind:        interfaces.SubjectIDUserID,
	})
	w := httptest.NewRecorder()
	f.handler.UpdateUser(w, req.WithContext(ctx))
	return w
}

func (f *roleAssignFixture) storedUser(t *testing.T, userID uint64) *iam.User {
	t.Helper()
	user, err := f.identity.GetUser(context.Background(), "acme", userID)
	require.NoError(t, err)
	return user
}

func TestUpdateUser_CrossUserAuthMethodsWithoutTenantsCreateIsForbidden(t *testing.T) {
	f := newRoleAssignFixture(t, true)
	victim := f.createVictim(t)

	w := f.updateUserID(victim.ID, `{"auth_methods":["webauthn"]}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, []string{"piv"}, f.storedUser(t, victim.ID).AuthMethods)
}

func TestUpdateUser_CrossUserEmailWithoutTenantsCreateIsForbidden(t *testing.T) {
	f := newRoleAssignFixture(t, true)
	victim := f.createVictim(t)

	w := f.updateUserID(victim.ID, `{"email":"mallory2@acme.com"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "victim@acme.com", f.storedUser(t, victim.ID).Email)
}

func TestUpdateUser_CrossUserAuthMethodsWithTenantsCreatePasses(t *testing.T) {
	f := newRoleAssignFixture(t, false)
	victim := f.createVictim(t)

	w := f.updateUserID(victim.ID, `{"auth_methods":["webauthn"]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []string{"webauthn"}, f.storedUser(t, victim.ID).AuthMethods)
}

func TestUpdateUser_SelfEmailPassesWithoutTenantsCreate(t *testing.T) {
	f := newRoleAssignFixture(t, true)

	w := f.updateUserID(f.user.ID, `{"email":"mallory2@acme.com"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "mallory2@acme.com", f.storedUser(t, f.user.ID).Email)
	assert.Empty(t, f.authz.made(), "a self email change consulted the authorizer")
}

func TestUpdateUser_CrossUserNameNeedsNoTenantsCreate(t *testing.T) {
	f := newRoleAssignFixture(t, true)
	victim := f.createVictim(t)

	w := f.updateUserID(victim.ID, `{"name":"Victim"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "Victim", f.storedUser(t, victim.ID).Name)
	assert.Empty(t, f.authz.made(), "a name-only update consulted the authorizer")
}
