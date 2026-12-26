//go:build rest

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

package rest

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/quic-go/quic-go/http3"
	"github.com/stretchr/testify/require"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	quictransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/quic"
)

type mockQuicBaaSWithFleetNodeDeclarations struct {
	*testutil.MockQuicBaaS
	declarations service.FleetNodeDeclarationService
}

func (m *mockQuicBaaSWithFleetNodeDeclarations) FleetNodeDeclarations() service.FleetNodeDeclarationService {
	return m.declarations
}

// fleetNodeDeclarationCaller returns a function that calls the four routes as
// a tenant's caller.
func fleetNodeDeclarationCaller(t *testing.T, declarations service.FleetNodeDeclarationService) func(tenant, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	server, _, cleanup := setupMockServer(t)
	t.Cleanup(cleanup)
	server.service = &mockQuicBaaSWithFleetNodeDeclarations{MockQuicBaaS: testutil.NewMockQuicBaaS(), declarations: declarations}
	router := chi.NewRouter()
	router.Post("/api/v1/fleet/declared-nodes", server.HandleDeclareFleetNode)
	router.Get("/api/v1/fleet/declared-nodes", server.HandleListFleetNodeDeclarations)
	router.Get("/api/v1/fleet/declared-nodes/{id}", server.HandleGetFleetNodeDeclaration)
	router.Delete("/api/v1/fleet/declared-nodes/{id}", server.HandleDeleteFleetNodeDeclaration)
	return func(tenant, method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/fleet/declared-nodes"+target, strings.NewReader(body))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req.WithContext(tenantctx.WithTenant(context.Background(), tenant)))
		return w
	}
}

func TestFleetNodeDeclarationRoutes(t *testing.T) {
	svc := service.NewFleetNodeDeclarationService()
	require.NoError(t, svc.(service.FleetNodeDeclarationBinder).BindFleetNodeDeclarations(orchestration.NewMemoryTaskKV()))
	call := fleetNodeDeclarationCaller(t, svc)

	w := call("acme", http.MethodGet, "", "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"declarations":[]`)

	w = call("acme", http.MethodPost, "", `{"name":"node-a","dns_names":["a.example.com"]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	created, err := svc.GetFleetNodeDeclarationByName(tenantctx.WithTenant(context.Background(), "acme"), "", "node-a")
	require.NoError(t, err)
	want, err := json.Marshal(created)
	require.NoError(t, err)
	require.Contains(t, w.Body.String(), string(want))

	for _, target := range []string{"/" + created.ID, "?name=node-a", ""} {
		w = call("acme", http.MethodGet, target, "")
		require.Equal(t, http.StatusOK, w.Code, target)
		require.Contains(t, w.Body.String(), string(want), target)
	}

	for name, c := range map[string]struct {
		tenant, method, target, body string
		status                       int
	}{
		"name reserved":           {"acme", http.MethodPost, "", `{"name":"node-a"}`, http.StatusConflict},
		"invalid name":            {"acme", http.MethodPost, "", `{"name":"Node"}`, http.StatusBadRequest},
		"malformed body":          {"acme", http.MethodPost, "", `{`, http.StatusBadRequest},
		"unknown name":            {"acme", http.MethodGet, "?name=nope", "", http.StatusNotFound},
		"empty name":              {"acme", http.MethodGet, "?name=", "", http.StatusNotFound},
		"unknown id":              {"acme", http.MethodGet, "/nope", "", http.StatusNotFound},
		"another tenant's get":    {"other", http.MethodGet, "/" + created.ID, "", http.StatusNotFound},
		"another tenant's delete": {"other", http.MethodDelete, "/" + created.ID, "", http.StatusNotFound},
		"naming another tenant":   {"other", http.MethodGet, "?tenant_id=acme", "", http.StatusForbidden},
	} {
		w := call(c.tenant, c.method, c.target, c.body)
		require.Equal(t, c.status, w.Code, "%s: %s", name, w.Body.String())
	}

	require.Equal(t, http.StatusNoContent, call("acme", http.MethodDelete, "/"+created.ID, "").Code)
	require.Equal(t, http.StatusNotFound, call("acme", http.MethodGet, "/"+created.ID, "").Code)
}

// builtInRoleServicer resolves a role to its built-in grants.
type builtInRoleServicer struct {
	role.RoleServicer
}

func (builtInRoleServicer) ResolvePermissions(_ context.Context, roles []string) ([]permission.Permission, error) {
	var granted []permission.Permission
	for _, name := range roles {
		granted = append(granted, qrdbsdk.PermissionsForRole(name)...)
	}
	return granted, nil
}

// go-qrdb authorizes these routes before their handlers run. Its authorizer
// lets a tenant's admins and operators declare and delete a node; the other
// built-in roles only read, and nobody acts in another tenant.
func TestFleetNodeDeclarationRoutes_BuiltInRoles(t *testing.T) {
	quicbaaspermission.Register()
	authorizer := rbac.New(builtInRoleServicer{})
	for _, route := range []struct {
		method, path string
		writes       bool
	}{
		{http.MethodPost, "/api/v1/fleet/declared-nodes", true},
		{http.MethodDelete, "/api/v1/fleet/declared-nodes/{id}", true},
		{http.MethodGet, "/api/v1/fleet/declared-nodes", false},
		{http.MethodGet, "/api/v1/fleet/declared-nodes/{id}", false},
	} {
		resource, action, ok := routePermissionForPath(route.path, route.method)
		require.True(t, ok, "%s %s has no permission", route.method, route.path)
		for name, manages := range map[string]bool{
			permission.RoleAdmin: true, permission.RoleOperator: true,
			permission.RoleUser: false, permission.RoleAuditor: false,
		} {
			caller := &qrdbauth.Identity{Subject: "caller", TenantID: "acme", Roles: []string{name}}
			err := authorizer.Authorize(tenant.WithTenantID(context.Background(), "acme"), caller, resource, action)
			require.Equal(t, manages || !route.writes, err == nil, "%s %s as %s: %v", route.method, route.path, name, err)
			require.Error(t, authorizer.Authorize(tenant.WithTenantID(context.Background(), "other"), caller, resource, action),
				"%s %s as %s of another tenant", route.method, route.path, name)
		}
	}
}

// The SDK's QUIC transport drives the four routes of the real router over
// HTTP/3. In front of the router go-qrdb's authorizer decides, as it does in
// production: the caller's token names a tenant and a built-in role.
func TestFleetNodeDeclarationRoutes_OverHTTP3(t *testing.T) {
	quicbaaspermission.Register()
	svc := service.NewFleetNodeDeclarationService()
	require.NoError(t, svc.(service.FleetNodeDeclarationBinder).BindFleetNodeDeclarations(orchestration.NewMemoryTaskKV()))
	server, _, cleanup := setupMockServer(t)
	t.Cleanup(cleanup)
	server.service = &mockQuicBaaSWithFleetNodeDeclarations{MockQuicBaaS: testutil.NewMockQuicBaaS(), declarations: svc}
	authorizer := rbac.New(builtInRoleServicer{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID, roleName, _ := strings.Cut(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "/")
		resource, action, ok := routePermissionForPath(r.URL.Path, r.Method)
		caller := &qrdbauth.Identity{Subject: "caller", TenantID: tenantID, Roles: []string{roleName}}
		ctx := tenantctx.WithTenant(tenant.WithTenantID(r.Context(), tenantID), tenantID)
		if !ok || authorizer.Authorize(ctx, caller, resource, action) != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		server.router.ServeHTTP(w, r.WithContext(ctx))
	})

	packetConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	cert, roots := newHTTP3InteropCertificate(t)
	h3 := &http3.Server{Handler: handler, TLSConfig: http3.ConfigureTLSConfig(&tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
	})}
	served := make(chan error, 1)
	go func() { served <- h3.Serve(packetConn) }()
	t.Cleanup(func() {
		require.NoError(t, h3.Close())
		require.ErrorIs(t, <-served, http.ErrServerClosed)
		require.NoError(t, packetConn.Close())
	})
	client := func(token string) orchestratorSDK.Client {
		tr, err := quictransport.New(&sdktransport.Config{
			Address: packetConn.LocalAddr().String(), Timeout: 10 * time.Second,
			TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots},
		}, quictransport.WithAuthToken(token))
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, tr.Close()) })
		return orchestratorSDK.NewClient(tr)
	}
	ctx := t.Context()
	admin, reader, other := client("acme/"+permission.RoleAdmin), client("acme/"+permission.RoleUser), client("other/"+permission.RoleAdmin)

	node, err := admin.DeclareFleetNode(ctx, &orchestratorSDK.DeclareFleetNodeRequest{Name: "node-a", DNSNames: []string{"a.example.com"}})
	require.NoError(t, err)
	require.Equal(t, "acme", node.TenantID)
	byID := &orchestratorSDK.GetFleetNodeDeclarationRequest{ID: node.ID}
	remove := &orchestratorSDK.DeleteFleetNodeDeclarationRequest{ID: node.ID}

	_, err = reader.DeclareFleetNode(ctx, &orchestratorSDK.DeclareFleetNodeRequest{Name: "node-b"})
	require.True(t, sdkerrors.IsForbidden(err), "declare without the permission: %v", err)
	_, err = reader.DeleteFleetNodeDeclaration(ctx, remove)
	require.True(t, sdkerrors.IsForbidden(err), "delete without the permission: %v", err)

	theirs, err := other.ListFleetNodeDeclarations(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, theirs.Declarations, "another tenant's node is listed")
	_, err = other.GetFleetNodeDeclaration(ctx, byID)
	require.True(t, sdkerrors.IsNotFound(err), "get another tenant's node: %v", err)
	_, err = other.DeleteFleetNodeDeclaration(ctx, remove)
	require.True(t, sdkerrors.IsNotFound(err), "delete another tenant's node: %v", err)

	got, err := admin.GetFleetNodeDeclaration(ctx, byID)
	require.NoError(t, err)
	require.Equal(t, node, got)
	list, err := admin.ListFleetNodeDeclarations(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, []*orchestratorSDK.FleetNodeDeclaration{node}, list.Declarations)
	_, err = admin.DeleteFleetNodeDeclaration(ctx, remove)
	require.NoError(t, err)
	_, err = admin.GetFleetNodeDeclaration(ctx, byID)
	require.True(t, sdkerrors.IsNotFound(err), "get after the delete: %v", err)
}

func TestFleetNodeDeclarationRoutes_Unavailable(t *testing.T) {
	call := fleetNodeDeclarationCaller(t, nil)
	for _, c := range [][2]string{{http.MethodPost, ""}, {http.MethodGet, ""}, {http.MethodGet, "/id"}, {http.MethodDelete, "/id"}} {
		require.Equal(t, http.StatusServiceUnavailable, call("acme", c[0], c[1], `{"name":"a"}`).Code, "%v", c)
	}
}
