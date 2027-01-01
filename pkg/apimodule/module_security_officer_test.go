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
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	qrdbpermission "github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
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
	quicbaaspermission.RegisterVocabulary()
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

// countingFacade is a QuicBaaS facade that counts the cache flushes that
// reach it.
func countingFacade(flushes *int) *mocks.MockQuicBaaS {
	return &mocks.MockQuicBaaS{
		ClearCacheFunc: func(context.Context, *service.ClearCacheRequest) (*service.ClearCacheResponse, error) {
			*flushes++
			return &service.ClearCacheResponse{}, nil
		},
	}
}

// callClearCache invokes the ClearCache method reg holds as the host's
// server dispatches it once its own authorizer admitted the call: with no
// interceptor chain, as the QUIC projection calls it, and through a chain
// that only continues, as a gRPC server with interceptors does.
func callClearCache(t *testing.T, reg *capturingRegistrar, ctx context.Context, chained bool) error {
	t.Helper()
	md, ok := reg.method(pb.QuicBaaS_ServiceDesc.ServiceName, "ClearCache")
	require.True(t, ok, "ClearCache is not registered")
	var chain grpc.UnaryServerInterceptor
	if chained {
		chain = func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
			return handler(ctx, req)
		}
	}
	_, err := md.Handler(nil, ctx, func(any) error { return nil }, chain)
	return err
}

// The flush the module registers on gRPC and on QUIC reaches the backend for
// the Security Officer alone: the seeded Owner, whom the host's RBAC
// decision admits, is refused at the registered method itself.
func TestStandaloneModule_RegisteredGRPCAndQUICFlushNeedTheSecurityOfficer(t *testing.T) {
	store := newSeededRoleStore(t)
	flushes := 0
	facade := countingFacade(&flushes)
	m, err := NewModule(func() service.QuicBaaS { return facade }, testLogger(t),
		WithSecurityOfficerRoles(func() qrdbsdk.RoleNameResolver { return store }))
	require.NoError(t, err)

	for name, register := range map[string]func(grpc.ServiceRegistrar){
		"grpc": m.RegisterGRPC,
		"quic": m.RegisterQUIC,
	} {
		t.Run(name, func(t *testing.T) {
			reg := &capturingRegistrar{}
			register(reg)
			for _, chained := range []bool{false, true} {
				flushes = 0
				assert.Equal(t, codes.PermissionDenied,
					status.Code(callClearCache(t, reg, store.caller(t, qrdbsdk.RoleNameOwner), chained)))
				assert.Zero(t, flushes, "the Owner's flush must not reach the backend")
				require.NoError(t, callClearCache(t, reg, store.caller(t, qrdbsdk.RoleNameSO), chained))
				assert.Equal(t, 1, flushes, "the Security Officer's flush reaches the backend")
			}
		})
	}
}

// accountSeededRoleStore is seededRoleStore plus the account lookup: the
// role identifiers each system-tenant account holds now.
type accountSeededRoleStore struct {
	*seededRoleStore
	accounts map[uint64][]string
}

// Compile-time interface check.
var _ SecurityOfficerAccountRoles = accountSeededRoleStore{}

func (s accountSeededRoleStore) StoredRoleIDs(_ context.Context, tenantID string, userID uint64) ([]string, error) {
	if tenantID != qrdbsdk.SystemTenantID {
		return nil, nil
	}
	return s.accounts[userID], nil
}

// officerBearer is the identity a Security Officer's bearer token resolves
// to: its sub, tenant and verified uid, but no role identifiers.
func officerBearer(userID uint64) context.Context {
	return qrdbsdk.WithIdentity(context.Background(), auth.MarkTokenSubject(&qrdbsdk.Identity{
		Subject: "officer", TenantID: qrdbsdk.SystemTenantID,
		ScopePermissions: []string{string(quicbaaspermission.SharedStateManage)},
	}, userID))
}

// The registered flush serves a Security Officer's bearer, decided by the
// roles its account holds, on gRPC and on QUIC. A role store that cannot
// read an account's roles cannot decide the bearer: the flush answers
// Unavailable and never reaches the backend.
func TestStandaloneModule_RegisteredFlushDecidesAnOfficerBearerByItsAccount(t *testing.T) {
	const officer = uint64(42)
	seeded := newSeededRoleStore(t)
	withLookup := accountSeededRoleStore{seededRoleStore: seeded,
		accounts: map[uint64][]string{officer: {seeded.byName[qrdbsdk.RoleNameSO].ID}}}
	for name, tc := range map[string]struct {
		store qrdbsdk.RoleNameResolver
		code  codes.Code
	}{
		"with the account lookup":    {store: withLookup, code: codes.OK},
		"without the account lookup": {store: seeded, code: codes.Unavailable},
	} {
		t.Run(name, func(t *testing.T) {
			flushes := 0
			facade := countingFacade(&flushes)
			m, err := NewModule(func() service.QuicBaaS { return facade }, testLogger(t),
				WithSecurityOfficerRoles(func() qrdbsdk.RoleNameResolver { return tc.store }))
			require.NoError(t, err)
			for transport, register := range map[string]func(grpc.ServiceRegistrar){
				"grpc": m.RegisterGRPC,
				"quic": m.RegisterQUIC,
			} {
				reg := &capturingRegistrar{}
				register(reg)
				for _, chained := range []bool{false, true} {
					flushes = 0
					err := callClearCache(t, reg, officerBearer(officer), chained)
					assert.Equalf(t, tc.code, status.Code(err), "%s chained=%v: %v", transport, chained, err)
					want := 0
					if tc.code == codes.OK {
						want = 1
					}
					assert.Equalf(t, want, flushes, "%s chained=%v", transport, chained)
				}
			}
		})
	}
}
