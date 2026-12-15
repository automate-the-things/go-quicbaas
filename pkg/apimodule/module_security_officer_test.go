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

package apimodule

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	qrdbpermission "github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// clearCacheMethod is the gRPC flush of the response cache every tenant
// shares.
const clearCacheMethod = "/quicbaas.v1.QuicBaaS/ClearCache"

// seededRoleStore holds the system tenant's roles as a standalone host's
// first boot seeds them on qrdb's standard RBAC authorizer: the built-in
// roles and the Owner, which holds every registered permission.
type seededRoleStore struct {
	role.RoleServicer
	byID   map[string]*role.Role
	byName map[string]*role.Role
}

func newSeededRoleStore(t *testing.T) *seededRoleStore {
	t.Helper()
	// What NewModule registers on a host that never calls server.NewServer.
	quicbaaspermission.RegisterSecurityOfficerOnly()
	store := &seededRoleStore{byID: map[string]*role.Role{}, byName: map[string]*role.Role{}}
	for _, r := range append(role.BuiltInRoles(qrdbsdk.SystemTenantID), role.OwnerRole(qrdbsdk.SystemTenantID)) {
		store.byID[r.ID] = r
		store.byName[r.Name] = r
	}
	require.Contains(t, store.byName[qrdbsdk.RoleNameOwner].Permissions, qrdbpermission.Permission(quicbaaspermission.SharedStateManage),
		"the seeded Owner holds every registered permission")
	return store
}

func (s *seededRoleStore) ResolvePermissions(_ context.Context, roleIDs []string) ([]qrdbpermission.Permission, error) {
	var out []qrdbpermission.Permission
	for _, id := range roleIDs {
		if r, ok := s.byID[id]; ok {
			out = append(out, r.Permissions...)
		}
	}
	return out, nil
}

func (s *seededRoleStore) GetRoleByName(_ context.Context, tenantID, name string) (*role.Role, error) {
	if r, ok := s.byName[name]; ok && r.TenantID == tenantID {
		return r, nil
	}
	return nil, &role.RoleNotFoundError{}
}

func (s *seededRoleStore) caller(t *testing.T, name string) context.Context {
	t.Helper()
	r, ok := s.byName[name]
	require.Truef(t, ok, "no %s role", name)
	return qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: name, TenantID: qrdbsdk.SystemTenantID, Roles: []string{r.ID}})
}

func standaloneModule(t *testing.T, opts ...Option) *Module {
	t.Helper()
	m, err := NewModule(func() service.QuicBaaS { return nil }, testLogger(t), opts...)
	require.NoError(t, err)
	return m
}

// A host that mounts the module directly decides ClearCache's method grant
// with qrdb's standard RBAC authorizer, which admits the seeded system Owner.
// The module's own gate refuses it: the flush is the Security Officer's
// alone (#3453).
func TestStandaloneModule_SeededOwnerCannotFlush(t *testing.T) {
	store := newSeededRoleStore(t)
	m := standaloneModule(t, WithSecurityOfficerRoles(func() qrdbsdk.RoleNameResolver { return store }))
	require.Equal(t, string(quicbaaspermission.SharedStateManage), fullMethodPermission(clearCacheMethod))

	owner := store.caller(t, qrdbsdk.RoleNameOwner)
	require.NoError(t, rbac.New(store).Authorize(owner, qrdbsdk.IdentityFromContext(owner), "shared_state", "manage"),
		"the host's RBAC decision alone admits the seeded Owner")
	assert.Equal(t, codes.PermissionDenied, status.Code(m.gateRequest(owner, clearCacheMethod, nil)))

	assert.NoError(t, m.gateRequest(store.caller(t, qrdbsdk.RoleNameSO), clearCacheMethod, nil))
	// A method that is not reserved is the host's to decide.
	assert.NoError(t, m.gateRequest(owner, "/quicbaas.v1.QuicBaaS/GetCacheStats", nil))
}

// The REST flush route answers 403 to the seeded Owner and serves the
// Security Officer.
func TestStandaloneModule_RESTFlushNeedsTheSecurityOfficer(t *testing.T) {
	store := newSeededRoleStore(t)
	m := standaloneModule(t, WithSecurityOfficerRoles(func() qrdbsdk.RoleNameResolver { return store }))
	served := 0
	h := m.securityOfficerHTTP(quicbaaspermission.SharedStateManage, func(w http.ResponseWriter, _ *http.Request) {
		served++
		w.WriteHeader(http.StatusNoContent)
	})

	flush := func(ctx context.Context) int {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodPost, "/api/v1/cache/clear", nil).WithContext(ctx))
		return rec.Code
	}
	assert.Equal(t, http.StatusForbidden, flush(store.caller(t, qrdbsdk.RoleNameOwner)))
	assert.Equal(t, 0, served)
	assert.Equal(t, http.StatusNoContent, flush(store.caller(t, qrdbsdk.RoleNameSO)))
	assert.Equal(t, 1, served)
}

// The MCP flush tool's decision is the same check.
func TestStandaloneModule_MCPFlushNeedsTheSecurityOfficer(t *testing.T) {
	store := newSeededRoleStore(t)
	m := standaloneModule(t, WithSecurityOfficerRoles(func() qrdbsdk.RoleNameResolver { return store }))
	var denied *qrdbsdk.PermissionDeniedError
	require.ErrorAs(t, m.requireSecurityOfficer(store.caller(t, qrdbsdk.RoleNameOwner), quicbaaspermission.SharedStateManage), &denied)
	assert.NoError(t, m.requireSecurityOfficer(store.caller(t, qrdbsdk.RoleNameSO), quicbaaspermission.SharedStateManage))
}

// A host that wires no role store cannot decide the reserved permission, and
// every flush fails closed, the Security Officer's included.
func TestStandaloneModule_NoRoleStoreFailsClosed(t *testing.T) {
	store := newSeededRoleStore(t)
	m := standaloneModule(t)
	assert.Equal(t, codes.Unavailable, status.Code(m.gateRequest(store.caller(t, qrdbsdk.RoleNameSO), clearCacheMethod, nil)))

	rec := httptest.NewRecorder()
	m.securityOfficerHTTP(quicbaaspermission.SharedStateManage, func(http.ResponseWriter, *http.Request) {
		t.Fatal("served without a decision")
	})(rec, httptest.NewRequest(http.MethodPost, "/api/v1/cache/clear", nil).WithContext(store.caller(t, qrdbsdk.RoleNameSO)))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
