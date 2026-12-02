//go:build rest && !integration

package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// The role ceiling decided by the production go-qrdb authorizer over roles
// kept in the node's canonical role storage. The REST tests prove the rule
// against a fake authorizer; these prove it against the composed node
// authorizer the REST server is wired to in production
// (restBarrierScopeAuthorizer over the captured node authorizer), with the
// caller's roles and the written roles both held in the node's role store.
//
// Each write makes the decision the REST handler makes
// (Server.authorizeRoleCeiling): iam.CheckRoleCeiling with a decider that
// asks the authorizer under the target tenant, with the caller's own
// identity. The write reaches storage only when the ceiling holds.

const ceilingQRDBTenant = "tenant-ceiling"

type ceilingQRDBFixture struct {
	srv   *Server
	store *iam.IdentityStore
	authz qrdbsdk.Authorizer
}

func newCeilingQRDBFixture(t *testing.T) *ceilingQRDBFixture {
	t.Helper()
	srv := withTempServer(t)
	node := buildMemoryStandaloneNode(t, srv.nodeAuthorizerCapture())
	t.Cleanup(func() { require.NoError(t, node.Close()) })
	srv.qrdbNode = node
	require.NotNil(t, srv.capturedNodeAuthorizer(), "the node authorizer is captured")

	store := iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: iam.NewMemoryStorage(),
		RoleStorage: iam.NewQRDBRoleStorage(nodeRoleClient{rc: node.Client().Roles()}),
	})
	ctx := context.Background()
	for _, r := range qrdbsdk.BuiltInRoles(ceilingQRDBTenant) {
		perms := make([]string, 0, len(r.Permissions))
		for _, p := range r.Permissions {
			perms = append(perms, string(p))
		}
		_, err := store.CreateRole(ctx, ceilingQRDBTenant, iam.CreateRoleOptions{
			ID: r.ID, Name: r.Name, Permissions: perms,
		})
		require.NoErrorf(t, err, "seeding built-in role %q", r.Name)
	}

	return &ceilingQRDBFixture{srv: srv, store: store, authz: &restBarrierScopeAuthorizer{server: srv}}
}

// seedRole stores a role directly, bypassing the ceiling: it sets up the
// caller's own grants and the roles a test then tries to change.
func (f *ceilingQRDBFixture) seedRole(t *testing.T, tenantID, id string, perms ...string) {
	t.Helper()
	_, err := f.store.CreateRole(context.Background(), tenantID, iam.CreateRoleOptions{
		ID: id, Name: id, Permissions: perms,
	})
	require.NoErrorf(t, err, "seeding role %q in %q", id, tenantID)
}

// ceiling is the handler's decision: every permission in perms must be
// authorized for caller in tenantID.
func (f *ceilingQRDBFixture) ceiling(caller *qrdbsdk.Identity, tenantID string, perms []string) error {
	ctx := qrdbsdk.ContextWithTenant(context.Background(), tenantID)
	return iam.CheckRoleCeiling(perms, func(resource, action string) error {
		return f.authz.Authorize(ctx, caller, resource, action)
	})
}

// createRole writes a new role only when the ceiling holds.
func (f *ceilingQRDBFixture) createRole(caller *qrdbsdk.Identity, tenantID, id string, perms ...string) error {
	if err := f.ceiling(caller, tenantID, perms); err != nil {
		return err
	}
	_, err := f.store.CreateRole(context.Background(), tenantID, iam.CreateRoleOptions{
		ID: id, Name: id, Permissions: perms,
	})
	return err
}

// updateRole replaces a role's permissions only when the ceiling holds.
func (f *ceilingQRDBFixture) updateRole(caller *qrdbsdk.Identity, tenantID, id string, perms ...string) error {
	if err := f.ceiling(caller, tenantID, perms); err != nil {
		return err
	}
	_, err := f.store.UpdateRole(context.Background(), tenantID, id, iam.UpdateRoleOptions{Permissions: &perms})
	return err
}

func (f *ceilingQRDBFixture) rolePerms(t *testing.T, tenantID, id string) []string {
	t.Helper()
	role, err := f.store.GetRole(context.Background(), tenantID, id)
	require.NoErrorf(t, err, "reading role %q back", id)
	return role.Permissions
}

func tenantCaller(subject string, roles ...string) *qrdbsdk.Identity {
	return &qrdbsdk.Identity{Subject: subject, TenantID: ceilingQRDBTenant, Roles: roles}
}

// Covering wildcard grants succeed: a caller holding kv:* in the target
// tenant may create a role granting specific kv verbs, and raise an existing
// role to them.
func TestRoleCeiling_QRDB_CoveringWildcardSucceeds(t *testing.T) {
	f := newCeilingQRDBFixture(t)
	f.seedRole(t, ceilingQRDBTenant, "ceil-kv-all", "kv:*")
	f.seedRole(t, ceilingQRDBTenant, "ceil-target", "kv:get")
	caller := tenantCaller("kv-admin", "ceil-kv-all")

	require.NoError(t, f.createRole(caller, ceilingQRDBTenant, "ceil-writer", "kv:get", "kv:put"))
	assert.ElementsMatch(t, []string{"kv:get", "kv:put"}, f.rolePerms(t, ceilingQRDBTenant, "ceil-writer"))

	require.NoError(t, f.updateRole(caller, ceilingQRDBTenant, "ceil-target", "kv:get", "kv:put", "kv:delete"))
	assert.ElementsMatch(t, []string{"kv:get", "kv:put", "kv:delete"}, f.rolePerms(t, ceilingQRDBTenant, "ceil-target"))
}

// The REST cases below drive the real role handlers, mounted through
// BindRoute as production mounts them, with the production authorizer and
// the node-backed role store. A refusal is proven by its response and by the
// store being unchanged after it.

// ceilingRESTService serves the fixture's node-backed identity store to the
// REST role handlers.
type ceilingRESTService struct {
	*testutil.MockQuicBaaS
	store *iam.IdentityStore
}

func (s ceilingRESTService) GetIdentityStore(context.Context) (*iam.IdentityStore, error) {
	return s.store, nil
}

func ceilingRESTLogger(t *testing.T) *logger.Logger {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	return log
}

// restRouter mounts the production role create and update routes on a REST
// server wired to the fixture's authorizer and store.
func (f *ceilingQRDBFixture) restRouter(t *testing.T) http.Handler {
	t.Helper()
	svc := ceilingRESTService{MockQuicBaaS: testutil.NewMockQuicBaaS(), store: f.store}
	restSrv, err := restapi.NewServer(svc, restapi.DefaultConfig(), ceilingRESTLogger(t))
	require.NoError(t, err)
	restSrv.SetBarrierScopeAuthorizer(f.authz)

	want := map[string]bool{
		http.MethodPost + " /api/v1/tenants/{tenant_id}/roles/":         false,
		http.MethodPut + " /api/v1/tenants/{tenant_id}/roles/{role_id}": false,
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

// restDo sends one request as caller, with the identity and tenant the
// authentication middleware puts on a request.
func (f *ceilingQRDBFixture) restDo(t *testing.T, h http.Handler, caller *qrdbsdk.Identity, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	ctx := req.Context()
	if caller.TenantID == qrdbsdk.SystemTenantID {
		ctx = tenantctx.WithSystem(ctx)
	} else {
		ctx = tenantctx.WithTenant(ctx, caller.TenantID)
	}
	req = req.WithContext(qrdbsdk.WithIdentity(ctx, caller))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func assertCeilingRefused(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), "does not hold in the requested tenant")
}

// Through REST: a caller holding kv:* creates a role granting specific kv
// verbs and raises an existing role to them. The writes reach the store, so
// the refusals below are not refused for some other reason.
func TestRoleCeiling_QRDB_REST_CoveringWildcardSucceeds(t *testing.T) {
	f := newCeilingQRDBFixture(t)
	f.seedRole(t, ceilingQRDBTenant, "ceil-kv-all", "kv:*")
	f.seedRole(t, ceilingQRDBTenant, "ceil-target", "kv:get")
	caller := tenantCaller("kv-admin", "ceil-kv-all")
	h := f.restRouter(t)

	w := f.restDo(t, h, caller, http.MethodPost, "/api/v1/tenants/"+ceilingQRDBTenant+"/roles/",
		`{"id":"ceil-writer","name":"ceil-writer","permissions":["kv:get","kv:put"]}`)
	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
	assert.ElementsMatch(t, []string{"kv:get", "kv:put"}, f.rolePerms(t, ceilingQRDBTenant, "ceil-writer"))

	w = f.restDo(t, h, caller, http.MethodPut, "/api/v1/tenants/"+ceilingQRDBTenant+"/roles/ceil-target",
		`{"permissions":["kv:get","kv:put","kv:delete"]}`)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assert.ElementsMatch(t, []string{"kv:get", "kv:put", "kv:delete"}, f.rolePerms(t, ceilingQRDBTenant, "ceil-target"))
}

// assertRoleAbsent proves a refused create wrote nothing.
func (f *ceilingQRDBFixture) assertRoleAbsent(t *testing.T, tenantID, id string) {
	t.Helper()
	_, err := f.store.GetRole(context.Background(), tenantID, id)
	require.Error(t, err, "role %q must not exist after a refused create", id)
	assert.Truef(t, iam.IsRoleNotFound(err), "role %q: want not found, got %v", id, err)
}

// Through REST, a tenant caller cannot write a role granting a permission it
// does not hold, and specific grants do not let it delegate a wildcard. Each
// refusal leaves the store unchanged.
func TestRoleCeiling_QRDB_REST_RefusesAboveCallerGrants(t *testing.T) {
	rolesPath := "/api/v1/tenants/" + ceilingQRDBTenant + "/roles/"

	t.Run("missing permission", func(t *testing.T) {
		f := newCeilingQRDBFixture(t)
		f.seedRole(t, ceilingQRDBTenant, "ceil-kv-get", "kv:get")
		f.seedRole(t, ceilingQRDBTenant, "ceil-target", "kv:get")
		caller := tenantCaller("kv-reader", "ceil-kv-get")
		h := f.restRouter(t)

		w := f.restDo(t, h, caller, http.MethodPost, rolesPath,
			`{"id":"ceil-up","name":"ceil-up","permissions":["kv:get","kv:put"]}`)
		assertCeilingRefused(t, w)
		f.assertRoleAbsent(t, ceilingQRDBTenant, "ceil-up")

		w = f.restDo(t, h, caller, http.MethodPut, rolesPath+"ceil-target", `{"permissions":["kv:get","kv:put"]}`)
		assertCeilingRefused(t, w)
		assert.ElementsMatch(t, []string{"kv:get"}, f.rolePerms(t, ceilingQRDBTenant, "ceil-target"))
	})

	t.Run("specific grants do not delegate a wildcard", func(t *testing.T) {
		f := newCeilingQRDBFixture(t)
		f.seedRole(t, ceilingQRDBTenant, "ceil-kv-verbs", "kv:get", "kv:put", "kv:delete", "kv:list")
		f.seedRole(t, ceilingQRDBTenant, "ceil-target", "kv:get")
		caller := tenantCaller("kv-verbs", "ceil-kv-verbs")
		h := f.restRouter(t)

		w := f.restDo(t, h, caller, http.MethodPost, rolesPath,
			`{"id":"ceil-wild","name":"ceil-wild","permissions":["kv:*"]}`)
		assertCeilingRefused(t, w)
		f.assertRoleAbsent(t, ceilingQRDBTenant, "ceil-wild")

		w = f.restDo(t, h, caller, http.MethodPut, rolesPath+"ceil-target", `{"permissions":["kv:*"]}`)
		assertCeilingRefused(t, w)
		assert.ElementsMatch(t, []string{"kv:get"}, f.rolePerms(t, ceilingQRDBTenant, "ceil-target"))
	})

	t.Run("a grant the caller holds is written", func(t *testing.T) {
		f := newCeilingQRDBFixture(t)
		f.seedRole(t, ceilingQRDBTenant, "ceil-kv-get", "kv:get")
		caller := tenantCaller("kv-reader", "ceil-kv-get")
		h := f.restRouter(t)

		w := f.restDo(t, h, caller, http.MethodPost, rolesPath,
			`{"id":"ceil-same","name":"ceil-same","permissions":["kv:get"]}`)
		require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
		assert.ElementsMatch(t, []string{"kv:get"}, f.rolePerms(t, ceilingQRDBTenant, "ceil-same"))
	})
}
