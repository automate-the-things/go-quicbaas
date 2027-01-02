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

package mcp

import (
	"context"
	"errors"
	"testing"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// go-quicbaas#3104 and #3156 — the MCP tools that change state every tenant
// shares (the embedding cache flush, the default provider, the query cache
// flush and the cache configuration) require the cross-tenant
// shared_state:manage, as REST and gRPC do; admin:capabilities, which a tenant
// Admin holds, and an embedding:embed or embedding:list_models grant do not
// satisfy them. The read and generate tools keep their grants.
func TestEmbeddingAdminTools_RequireSharedStateManage(t *testing.T) {
	want := map[string]string{
		"quicbaas_embedding_cache_clear":    "shared_state:manage",
		"quicbaas_embedding_set_default":    "shared_state:manage",
		"quicbaas_cache_clear":              "shared_state:manage",
		"quicbaas_cache_config_update":      "shared_state:manage",
		"quicbaas_cache_stats":              "admin:status",
		"quicbaas_cache_config_get":         "admin:status",
		"quicbaas_embedding_generate":       "embedding:embed",
		"quicbaas_embedding_batch":          "embedding:embed",
		"quicbaas_embedding_list_providers": "embedding:list_models",
		"quicbaas_embedding_get_provider":   "embedding:list_models",
		"quicbaas_embedding_cache_stats":    "embedding:list_models",
	}
	for tool, perm := range want {
		resource, action, ok := getToolQRDBPermission(tool)
		if !ok {
			t.Errorf("tool %q has no permission mapping", tool)
			continue
		}
		got := resource + ":" + action
		if got != perm {
			t.Errorf("tool %q requires %s, want %s", tool, got, perm)
		}
		if perm == "shared_state:manage" && (got == "admin:capabilities" || got == "embedding:embed" || got == "embedding:list_models") {
			t.Errorf("tool %q is satisfied by a tenant-held grant %s", tool, got)
		}
	}
}

// embeddingFailingRoleServicer fails every role resolution, so a refusal
// proves the authorizer fails closed when it cannot learn the caller's grants.
type embeddingFailingRoleServicer struct {
	role.RoleServicer
}

func (embeddingFailingRoleServicer) ResolvePermissions(context.Context, []string) ([]permission.Permission, error) {
	return nil, errors.New("role store unavailable")
}

// authorizeEmbeddingAdminTool runs go-qrdb's real RBAC authorizer for the
// permission tool is mapped to, for a principal of identityTenant acting in
// targetTenant whose roles resolve through servicer.
func authorizeEmbeddingAdminTool(t *testing.T, servicer role.RoleServicer, tool, identityTenant, targetTenant string) error {
	t.Helper()
	quicbaaspermission.Register()
	resource, action, ok := getToolQRDBPermission(tool)
	if !ok {
		t.Fatalf("tool %q has no permission mapping", tool)
	}
	authorizer := rbac.New(servicer)
	identity := &qrdbauth.Identity{Subject: "embedding-caller", TenantID: identityTenant, Roles: []string{"admin"}}
	ctx := tenant.WithTenantID(context.Background(), targetTenant)
	return authorizer.Authorize(ctx, identity, resource, action)
}

// TestEmbeddingAdminTools_RealAuthorizer asks the real RBAC authorizer, not a
// string compare, whether the shared-state tools refuse an embedding-only
// caller and a tenant Admin, and admit a system-tenant holder of the permission (#3104, #3156).
func TestEmbeddingAdminTools_RealAuthorizer(t *testing.T) {
	shared := quicbaaspermission.SharedStateManage
	for _, tool := range []string{"quicbaas_embedding_cache_clear", "quicbaas_embedding_set_default", "quicbaas_cache_clear", "quicbaas_cache_config_update"} {
		t.Run(tool, func(t *testing.T) {
			for _, grant := range []permission.Permission{"embedding:embed", "embedding:list_models", "admin:capabilities"} {
				svc := &secretsVaultRoleServicer{granted: grant}
				if err := authorizeEmbeddingAdminTool(t, svc, tool, "tenant-a", "tenant-a"); err == nil {
					t.Errorf("%s admits a %s-only caller in its own tenant", tool, grant)
				}
				if err := authorizeEmbeddingAdminTool(t, svc, tool, qrdbsdk.SystemTenantID, qrdbsdk.SystemTenantID); err == nil {
					t.Errorf("%s admits a %s-only caller in the system tenant", tool, grant)
				}
			}
			// Cross-tenant: a tenant identity is refused even when its role
			// carries the permission, in its own tenant and in another.
			holder := &secretsVaultRoleServicer{granted: shared}
			if err := authorizeEmbeddingAdminTool(t, holder, tool, "tenant-a", "tenant-a"); err == nil {
				t.Errorf("%s admits a tenant identity holding %s in its own tenant", tool, shared)
			}
			if err := authorizeEmbeddingAdminTool(t, holder, tool, "tenant-a", "tenant-b"); err == nil {
				t.Errorf("%s admits a tenant identity holding %s in another tenant", tool, shared)
			}
			if err := authorizeEmbeddingAdminTool(t, holder, tool, qrdbsdk.SystemTenantID, qrdbsdk.SystemTenantID); err != nil {
				t.Errorf("%s refuses a system-tenant caller holding %s: %v", tool, shared, err)
			}
			if err := authorizeEmbeddingAdminTool(t, embeddingFailingRoleServicer{}, tool, qrdbsdk.SystemTenantID, qrdbsdk.SystemTenantID); err == nil {
				t.Errorf("%s admits a caller whose roles failed to resolve", tool)
			}
		})
	}
}
