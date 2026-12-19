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
	"errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"testing"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"

	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// =============================================================================
// go-quicbaas#3104 — the embedding operations that change state every tenant
// shares (the cache flush, the default provider, a provider's status) require
// the admin action PUT /api/v1/cache/config already uses, admin:capabilities.
// A caller holding only embedding:embed or embedding:list_models is refused.
//
// The gRPC and MCP planes pin the same grant:
//
//	gRPC: pkg/api/grpc/authz_embedding_parity_test.go
//	MCP:  pkg/api/mcp/embedding_admin_perms_test.go (quicbaas_embedding_cache_clear,
//	      quicbaas_embedding_set_default)
// =============================================================================

var embeddingAdminRoutes = []struct{ method, pattern string }{
	{"DELETE", "/api/v1/embedding/cache"},
	{"PUT", "/api/v1/embedding/providers/default"},
	{"PUT", "/api/v1/embedding/providers/{name}/status"},
}

// routeAdmits reports whether a caller holding grants passes the
// resource:action gate of the route spec.
func routeAdmits(spec RouteSpec, grants ...string) bool {
	need := spec.Resource + ":" + spec.Action
	for _, g := range grants {
		if g == need {
			return true
		}
	}
	return false
}

func TestEmbeddingAdminRoutes_RequireAdminCapabilities(t *testing.T) {
	specs := map[string]RouteSpec{}
	for _, s := range Routes() {
		specs[s.Method+" "+s.Pattern] = s
	}
	for _, r := range embeddingAdminRoutes {
		key := r.method + " " + r.pattern
		spec, ok := specs[key]
		if !ok {
			t.Errorf("route %q is not in Routes()", key)
			continue
		}
		t.Run(key, func(t *testing.T) {
			if spec.Auth != RouteAuthPermission {
				t.Fatalf("route %q auth = %v, want RouteAuthPermission", key, spec.Auth)
			}
			if got := spec.Resource + ":" + spec.Action; got != "admin:capabilities" {
				t.Fatalf("route %q requires %s, want admin:capabilities", key, got)
			}
			if routeAdmits(spec, "embedding:embed") {
				t.Errorf("route %q admits an embedding:embed-only caller", key)
			}
			if routeAdmits(spec, "embedding:list_models") {
				t.Errorf("route %q admits an embedding:list_models-only caller", key)
			}
			if routeAdmits(spec, "embedding:embed", "embedding:list_models") {
				t.Errorf("route %q admits a caller holding both embedding verbs", key)
			}
			if !routeAdmits(spec, "admin:capabilities") {
				t.Errorf("route %q refuses an admin:capabilities caller", key)
			}
		})
	}
}

// TestEmbeddingAdminRoutes_OtherEmbeddingRoutesUnchanged pins that the
// tightening touched no other embedding route.
func TestEmbeddingAdminRoutes_OtherEmbeddingRoutesUnchanged(t *testing.T) {
	want := map[string]string{
		"POST /api/v1/embedding/generate":            "embedding:embed",
		"POST /api/v1/embedding/batch":               "embedding:embed",
		"GET /api/v1/embedding/providers":            "embedding:list_models",
		"GET /api/v1/embedding/providers/{provider}": "embedding:list_models",
		"GET /api/v1/embedding/cache/stats":          "embedding:list_models",
	}
	for key, perm := range want {
		fp, ok := frozenRoutePermissions[key]
		if !ok {
			t.Errorf("route %q has no frozen permission entry", key)
			continue
		}
		if got := fp.resource + ":" + fp.action; got != perm {
			t.Errorf("route %q requires %s, want %s", key, got, perm)
		}
	}
}

// failingRoleServicer fails every role resolution, so a refusal proves the
// authorizer fails closed when it cannot learn the caller's grants.
type failingRoleServicer struct {
	role.RoleServicer
}

func (failingRoleServicer) ResolvePermissions(context.Context, []string) ([]permission.Permission, error) {
	return nil, errors.New("role store unavailable")
}

// authorizeEmbeddingAdminRoute runs go-qrdb's real RBAC authorizer for the
// frozen permission of method pattern, for a principal of identityTenant
// acting in targetTenant whose roles resolve through servicer.
func authorizeEmbeddingAdminRoute(t *testing.T, servicer role.RoleServicer, method, pattern, identityTenant, targetTenant string) error {
	t.Helper()
	quicbaaspermission.Register()
	resource, action, ok := routePermissionForPath(pattern, method)
	if !ok {
		t.Fatalf("%s %s resolved no frozen permission", method, pattern)
	}
	authorizer := rbac.New(servicer)
	identity := &qrdbauth.Identity{Subject: "embedding-caller", TenantID: identityTenant, Roles: []string{"admin"}}
	ctx := tenant.WithTenantID(context.Background(), targetTenant)
	return authorizer.Authorize(ctx, identity, resource, action)
}

// TestEmbeddingAdminRoutes_RealAuthorizer asks the real RBAC authorizer, not
// a string compare, whether each embedding admin route refuses an
// embedding-only caller and admits a system-tenant admin (#3104).
func TestEmbeddingAdminRoutes_RealAuthorizer(t *testing.T) {
	for _, r := range embeddingAdminRoutes {
		key := r.method + " " + r.pattern
		t.Run(key, func(t *testing.T) {
			for _, grant := range []permission.Permission{"embedding:embed", "embedding:list_models"} {
				svc := &singleGrantRoleServicer{granted: grant}
				if err := authorizeEmbeddingAdminRoute(t, svc, r.method, r.pattern, "tenant-a", "tenant-a"); err == nil {
					t.Errorf("%s admits a %s-only caller in its own tenant", key, grant)
				}
				if err := authorizeEmbeddingAdminRoute(t, svc, r.method, r.pattern, tenantctx.SystemTenantID, tenantctx.SystemTenantID); err == nil {
					t.Errorf("%s admits a %s-only caller in the system tenant", key, grant)
				}
			}
			admin := &singleGrantRoleServicer{granted: "admin:capabilities"}
			if err := authorizeEmbeddingAdminRoute(t, admin, r.method, r.pattern, tenantctx.SystemTenantID, tenantctx.SystemTenantID); err != nil {
				t.Errorf("%s refuses an admin:capabilities caller in the system tenant: %v", key, err)
			}
			if err := authorizeEmbeddingAdminRoute(t, failingRoleServicer{}, r.method, r.pattern, tenantctx.SystemTenantID, tenantctx.SystemTenantID); err == nil {
				t.Errorf("%s admits a caller whose roles failed to resolve", key)
			}
		})
	}
}
