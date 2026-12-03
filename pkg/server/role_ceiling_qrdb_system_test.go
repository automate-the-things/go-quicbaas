//go:build rest && !integration

package server

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// The role ceiling of a system administrator acting for a tenant, decided by
// the production go-qrdb authorizer through restBarrierScopeAuthorizer
// (go-quicbaas#2866 review). The caller is a system-tenant identity holding
// the system tenant's built-in admin role and no role in ceilingQRDBTenant;
// every decision is bound to ceilingQRDBTenant, the tenant the write names.
// go-qrdb decides each permission by its scope: a self-scoped permission is
// lifted for the system tenant, a tenant-only one is denied to it even when
// its role holds the permission.
//
// These tests are not a system-admin exemption. The owner decisions (#2866)
// are: the role ceiling has no exemption for the system admin (a tenant's
// first Admin is bound at provisioning and the tenant admin runs its own IAM
// inside the ceiling), and a system-tenant admin may act in a named tenant
// only subject to a second permission check in the target tenant and the
// ceiling, on every transport. go-qrdb's scope decision in the target tenant,
// pinned here, is that second check.

// ceilingTenantOnlyPerm is held by the system admin role and is tenant-only in go-qrdb's
// permission scope registry: the system tenant may not use it in another
// tenant.
const ceilingTenantOnlyPerm = "trust:read"

// ceilingSelfScopedPerm is held by the system admin role and is self-scoped
// in go-qrdb's permission scope registry: lifted for the system tenant.
const ceilingSelfScopedPerm = "users:read"

// systemCaller seeds the system tenant's built-in roles into the fixture's
// role store and returns a system administrator: an identity in the system
// tenant holding the built-in admin role there.
func (f *ceilingQRDBFixture) systemCaller(t *testing.T) *qrdbsdk.Identity {
	t.Helper()
	ctx := context.Background()
	for _, r := range qrdbsdk.BuiltInRoles(qrdbsdk.SystemTenantID) {
		perms := make([]string, 0, len(r.Permissions))
		for _, p := range r.Permissions {
			perms = append(perms, string(p))
		}
		_, err := f.store.CreateRole(ctx, qrdbsdk.SystemTenantID, iam.CreateRoleOptions{
			ID: r.ID, Name: r.Name, Permissions: perms,
		})
		require.NoErrorf(t, err, "seeding system built-in role %q", r.Name)
	}
	return &qrdbsdk.Identity{
		Subject:  "sys-admin",
		TenantID: qrdbsdk.SystemTenantID,
		Roles:    []string{qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameAdmin)},
	}
}

// seedUser creates a user in tenantID with no roles and returns its id.
func (f *ceilingQRDBFixture) seedUser(t *testing.T, tenantID, username string) uint64 {
	t.Helper()
	user, err := f.store.CreateUser(context.Background(), tenantID, iam.CreateUserOptions{
		Email:     username + "@example.com",
		Username:  username,
		Lifecycle: iam.LifecycleActive,
	})
	require.NoErrorf(t, err, "seeding user %q in %q", username, tenantID)
	return user.ID
}

func (f *ceilingQRDBFixture) userRoles(t *testing.T, tenantID string, userID uint64) []string {
	t.Helper()
	user, err := f.store.GetUser(context.Background(), tenantID, userID)
	require.NoErrorf(t, err, "reading user %d back", userID)
	return user.Roles
}

// restRouterWithAssign mounts the production role create, role update and
// role assign routes on a REST server wired to the fixture's authorizer and
// store.
func (f *ceilingQRDBFixture) restRouterWithAssign(t *testing.T) http.Handler {
	t.Helper()
	svc := ceilingRESTService{MockQuicBaaS: testutil.NewMockQuicBaaS(), store: f.store}
	restSrv, err := restapi.NewServer(svc, restapi.DefaultConfig(), ceilingRESTLogger(t))
	require.NoError(t, err)
	restSrv.SetBarrierScopeAuthorizer(f.authz)

	want := map[string]bool{
		http.MethodPost + " /api/v1/tenants/{tenant_id}/roles/":                false,
		http.MethodPut + " /api/v1/tenants/{tenant_id}/roles/{role_id}":        false,
		http.MethodPost + " /api/v1/tenants/{tenant_id}/users/{user_id}/roles": false,
	}
	router := chi.NewRouter()
	for _, spec := range restapi.Routes() {
		key := spec.Method + " " + spec.Pattern
		if _, ok := want[key]; !ok {
			continue
		}
		want[key] = true
		router.Method(spec.Method, spec.Pattern, restSrv.BindRoute(spec))
	}
	for key, found := range want {
		require.Truef(t, found, "route %s is registered", key)
	}
	return router
}

// Decided by the production go-qrdb authorizer through
// restBarrierScopeAuthorizer, with a system-tenant identity and the decision
// bound to the target tenant (go-quicbaas#2866 review). The system
// administrator cannot bind a tenant's built-in Operator role: the role grants
// tenant-only permissions go-qrdb denies to the system tenant. This pins the
// refusal the integration fixtures hit when they bind Operator for a tenant.
func TestRoleCeiling_QRDB_REST_SystemAdminCannotBindTenantOperator(t *testing.T) {
	f := newCeilingQRDBFixture(t)
	caller := f.systemCaller(t)
	userID := f.seedUser(t, ceilingQRDBTenant, "ceil-operator")
	before := f.userRoles(t, ceilingQRDBTenant, userID)
	h := f.restRouterWithAssign(t)

	operator := qrdbsdk.SystemRoleID(ceilingQRDBTenant, qrdbsdk.RoleNameOperator)
	w := f.restDo(t, h, caller, http.MethodPost,
		"/api/v1/tenants/"+ceilingQRDBTenant+"/users/"+strconv.FormatUint(userID, 10)+"/roles",
		`{"role_id":"`+operator+`"}`)
	assertCeilingRefused(t, w)
	assert.ElementsMatch(t, before, f.userRoles(t, ceilingQRDBTenant, userID))
	assert.NotContains(t, f.userRoles(t, ceilingQRDBTenant, userID), operator)
}

// Decided by the production go-qrdb authorizer through
// restBarrierScopeAuthorizer, with a system-tenant identity and the decision
// bound to the target tenant (go-quicbaas#2866 review). A permission the
// system admin holds in the system tenant but go-qrdb scopes tenant-only is
// not one it holds in another tenant: creating a role with it, or raising a
// role to it, is refused and leaves the store unchanged.
func TestRoleCeiling_QRDB_REST_SystemAdminRefusedTenantOnlyGrant(t *testing.T) {
	f := newCeilingQRDBFixture(t)
	caller := f.systemCaller(t)
	f.seedRole(t, ceilingQRDBTenant, "ceil-target", ceilingSelfScopedPerm)
	h := f.restRouterWithAssign(t)
	rolesPath := "/api/v1/tenants/" + ceilingQRDBTenant + "/roles/"

	w := f.restDo(t, h, caller, http.MethodPost, rolesPath,
		`{"id":"ceil-trust","name":"ceil-trust","permissions":["`+ceilingTenantOnlyPerm+`"]}`)
	assertCeilingRefused(t, w)
	f.assertRoleAbsent(t, ceilingQRDBTenant, "ceil-trust")

	// The PUT also names ceilingSelfScopedPerm, which the system admin may
	// grant here (TestRoleCeiling_QRDB_REST_SystemAdminAllowedGrant), so the
	// tenant-only permission alone is what refuses it.

	w = f.restDo(t, h, caller, http.MethodPut, rolesPath+"ceil-target",
		`{"permissions":["`+ceilingSelfScopedPerm+`","`+ceilingTenantOnlyPerm+`"]}`)
	assertCeilingRefused(t, w)
	assert.ElementsMatch(t, []string{ceilingSelfScopedPerm}, f.rolePerms(t, ceilingQRDBTenant, "ceil-target"))
}

// Decided by the production go-qrdb authorizer through
// restBarrierScopeAuthorizer, with a system-tenant identity and the decision
// bound to the target tenant (go-quicbaas#2866 review). A self-scoped
// permission the system admin holds through its admin role is lifted for the
// system tenant, so the system admin may grant it in another tenant.
func TestRoleCeiling_QRDB_REST_SystemAdminAllowedGrant(t *testing.T) {
	f := newCeilingQRDBFixture(t)
	caller := f.systemCaller(t)
	h := f.restRouterWithAssign(t)

	w := f.restDo(t, h, caller, http.MethodPost, "/api/v1/tenants/"+ceilingQRDBTenant+"/roles/",
		`{"id":"ceil-sys-read","name":"ceil-sys-read","permissions":["`+ceilingSelfScopedPerm+`"]}`)
	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
	assert.ElementsMatch(t, []string{ceilingSelfScopedPerm}, f.rolePerms(t, ceilingQRDBTenant, "ceil-sys-read"))
}
