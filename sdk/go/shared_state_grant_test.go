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

package quicbaas

import (
	"context"
	"testing"

	"github.com/jeremyhahn/go-qrdb/pkg/auth/authtest"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// TestNewServiceModule_StandaloneHostRefusesTenantAdminSharedStateManage
// drives the standalone SDK host path: a host that mounts the module with
// NewServiceModule and never builds server.NewServer (the other caller of
// permission.Register). The module's fallback grants must not make the
// declared shared_state:manage a self-scope Admin permission: it stays the
// cross-tenant permission of the system Security Officer alone (#3156), so a
// tenant Admin is refused the shared cache and embedding-provider writes in
// its own tenant.
func TestNewServiceModule_StandaloneHostRefusesTenantAdminSharedStateManage(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger.New: %v", err)
	}
	if _, err := NewServiceModule(func() service.QuicBaaS { return nil }, log); err != nil {
		t.Fatalf("NewServiceModule: %v", err)
	}

	const shared qrdbsdk.Permission = "shared_state:manage"
	if !qrdbsdk.IsPermissionRegistered(shared) {
		t.Fatalf("%s is not registered by module construction", shared)
	}
	for _, r := range []string{qrdbsdk.PermissionRoleAdmin, qrdbsdk.PermissionRoleOperator} {
		if qrdbsdk.HasPermissionRoleGrant(r, shared) {
			t.Errorf("module construction granted %s to %s", shared, r)
		}
	}
	if !qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleSO, shared) {
		t.Errorf("module construction left %s off the Security Officer", shared)
	}

	authz := rbac.New(authtest.BuiltInRoles(t, qrdbsdk.SystemTenantID, "tenant-a"))
	admin := authtest.AdminIdentity("tenant-a", "tenant-admin")
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "tenant-a")
	if err := authz.Authorize(ctx, admin, "shared_state", "manage"); err == nil {
		t.Fatal("a tenant Admin was admitted to shared_state:manage in its own tenant on a standalone module host")
	}

	so := &qrdbsdk.Identity{
		Subject:  "system-so",
		TenantID: qrdbsdk.SystemTenantID,
		Roles:    []string{qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO)},
	}
	if err := authz.Authorize(ctx, so, "shared_state", "manage"); err != nil {
		t.Fatalf("the system Security Officer was refused shared_state:manage: %v", err)
	}
}
