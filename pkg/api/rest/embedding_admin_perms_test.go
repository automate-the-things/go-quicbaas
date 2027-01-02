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
	"testing"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"

	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// go-quicbaas#3104 and #3156 — the operations that change state every tenant
// shares (the embedding cache flush, the default provider, a provider's
// status, the query cache flush and the cache configuration) require
// shared_state:manage, which qrdb scopes ScopeCross: only the
// system-tenant Security Officer holds it. A tenant Admin, which holds admin:capabilities, is refused,
// as is a caller holding only embedding:embed or embedding:list_models.
//
// The gRPC and MCP planes pin the same grant:
//
//	gRPC: pkg/api/grpc/authz_embedding_parity_test.go
//	MCP:  pkg/api/mcp/embedding_admin_perms_test.go (quicbaas_embedding_cache_clear,
//	      quicbaas_embedding_set_default, quicbaas_cache_clear,
//	      quicbaas_cache_config_update)
// =============================================================================

var embeddingAdminRoutes = []struct{ method, pattern string }{
	{"DELETE", "/api/v1/embedding/cache"},
	{"PUT", "/api/v1/embedding/providers/default"},
	{"PUT", "/api/v1/embedding/providers/{name}/status"},
	{"POST", "/api/v1/cache/clear"},
	{"PUT", "/api/v1/cache/config"},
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

func TestEmbeddingAdminRoutes_RequireSharedStateManage(t *testing.T) {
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
			if got := spec.Resource + ":" + spec.Action; got != string(quicbaaspermission.SharedStateManage) {
				t.Fatalf("route %q requires %s, want %s", key, got, quicbaaspermission.SharedStateManage)
			}
			for _, grant := range []string{"admin:capabilities", "embedding:embed", "embedding:list_models"} {
				if routeAdmits(spec, grant) {
					t.Errorf("route %q admits a %s-only caller", key, grant)
				}
			}
			if routeAdmits(spec, "admin:capabilities", "embedding:embed", "embedding:list_models") {
				t.Errorf("route %q admits a caller holding admin:capabilities and both embedding verbs", key)
			}
			if !routeAdmits(spec, string(quicbaaspermission.SharedStateManage)) {
				t.Errorf("route %q refuses a shared_state:manage caller", key)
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
// a string compare, whether each shared-state route refuses an embedding-only
// caller and a tenant Admin, and admits a system-tenant holder of the permission (#3104, #3156).
func TestEmbeddingAdminRoutes_RealAuthorizer(t *testing.T) {
	shared := quicbaaspermission.SharedStateManage
	for _, r := range embeddingAdminRoutes {
		key := r.method + " " + r.pattern
		t.Run(key, func(t *testing.T) {
			for _, grant := range []permission.Permission{"embedding:embed", "embedding:list_models", "admin:capabilities"} {
				svc := &singleGrantRoleServicer{granted: grant}
				if err := authorizeEmbeddingAdminRoute(t, svc, r.method, r.pattern, "tenant-a", "tenant-a"); err == nil {
					t.Errorf("%s admits a %s-only caller in its own tenant", key, grant)
				}
				if err := authorizeEmbeddingAdminRoute(t, svc, r.method, r.pattern, tenantctx.SystemTenantID, tenantctx.SystemTenantID); err == nil {
					t.Errorf("%s admits a %s-only caller in the system tenant", key, grant)
				}
			}
			// The state is process-wide, so a tenant identity is refused even
			// when its role carries the permission: it is cross-tenant
			// (#3156). Both its own tenant and another tenant are refused.
			holder := &singleGrantRoleServicer{granted: shared}
			if err := authorizeEmbeddingAdminRoute(t, holder, r.method, r.pattern, "tenant-a", "tenant-a"); err == nil {
				t.Errorf("%s admits a tenant identity holding %s in its own tenant", key, shared)
			}
			if err := authorizeEmbeddingAdminRoute(t, holder, r.method, r.pattern, "tenant-a", "tenant-b"); err == nil {
				t.Errorf("%s admits a tenant identity holding %s in another tenant", key, shared)
			}
			if err := authorizeEmbeddingAdminRoute(t, holder, r.method, r.pattern, tenantctx.SystemTenantID, tenantctx.SystemTenantID); err != nil {
				t.Errorf("%s refuses a system-tenant caller holding %s: %v", key, shared, err)
			}
			if err := authorizeEmbeddingAdminRoute(t, failingRoleServicer{}, r.method, r.pattern, tenantctx.SystemTenantID, tenantctx.SystemTenantID); err == nil {
				t.Errorf("%s admits a caller whose roles failed to resolve", key)
			}
		})
	}
}
