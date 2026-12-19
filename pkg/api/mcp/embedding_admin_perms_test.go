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
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"testing"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"

	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// go-quicbaas#3104 — the MCP tools that flush the shared embedding cache and
// change the default provider require admin:capabilities, as REST and gRPC
// do; an embedding:embed or embedding:list_models grant does not satisfy them.
// The read and generate tools keep their embedding:* grants.
func TestEmbeddingAdminTools_RequireAdminCapabilities(t *testing.T) {
	want := map[string]string{
		"quicbaas_embedding_cache_clear":    "admin:capabilities",
		"quicbaas_embedding_set_default":    "admin:capabilities",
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
		if perm == "admin:capabilities" && (got == "embedding:embed" || got == "embedding:list_models") {
			t.Errorf("tool %q is satisfied by an embedding-only grant", tool)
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
// string compare, whether the embedding admin tools refuse an embedding-only
// caller and admit a system-tenant admin (#3104).
func TestEmbeddingAdminTools_RealAuthorizer(t *testing.T) {
	for _, tool := range []string{"quicbaas_embedding_cache_clear", "quicbaas_embedding_set_default"} {
		t.Run(tool, func(t *testing.T) {
			for _, grant := range []permission.Permission{"embedding:embed", "embedding:list_models"} {
				svc := &secretsVaultRoleServicer{granted: grant}
				if err := authorizeEmbeddingAdminTool(t, svc, tool, "tenant-a", "tenant-a"); err == nil {
					t.Errorf("%s admits a %s-only caller in its own tenant", tool, grant)
				}
				if err := authorizeEmbeddingAdminTool(t, svc, tool, tenantctx.SystemTenantID, tenantctx.SystemTenantID); err == nil {
					t.Errorf("%s admits a %s-only caller in the system tenant", tool, grant)
				}
			}
			admin := &secretsVaultRoleServicer{granted: "admin:capabilities"}
			if err := authorizeEmbeddingAdminTool(t, admin, tool, tenantctx.SystemTenantID, tenantctx.SystemTenantID); err != nil {
				t.Errorf("%s refuses an admin:capabilities caller in the system tenant: %v", tool, err)
			}
			if err := authorizeEmbeddingAdminTool(t, embeddingFailingRoleServicer{}, tool, tenantctx.SystemTenantID, tenantctx.SystemTenantID); err == nil {
				t.Errorf("%s admits a caller whose roles failed to resolve", tool)
			}
		})
	}
}
