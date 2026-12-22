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

import "testing"

// =============================================================================
// go-quicbaas#3104 — the embedding operations that change state every tenant
// shares (the cache flush, the default provider, a provider's status) require
// the admin action PUT /api/v1/cache/config already uses, admin:capabilities.
// A caller holding only embedding:embed or embedding:list_models is refused.
//
// The gRPC and MCP planes pin the same grant:
//
//	gRPC: pkg/api/grpc/embedding_admin_perms_test.go
//	MCP:  pkg/api/mcp/authz_qrdb.go (quicbaas_embedding_cache_clear,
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
