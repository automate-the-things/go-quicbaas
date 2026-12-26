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

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-qrdb/pkg/auth/authtest"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
)

// capturedServices records the gRPC services a module registers.
type capturedServices map[string]*grpc.ServiceDesc

func (c capturedServices) RegisterService(desc *grpc.ServiceDesc, _ any) { c[desc.ServiceName] = desc }

// TestNewServiceModule_StandaloneHostRefusesOwnerSharedStateManage drives a
// shared-state write through the module as a standalone SDK host mounts it:
// go-qrdb's RBAC authorizer decides first, undecorated. A system Owner that
// first boot seeded with every registered permission passes that authorizer,
// so the module itself has to refuse it; only the Security Officer writes
// (#1656).
func TestNewServiceModule_StandaloneHostRefusesOwnerSharedStateManage(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger.New: %v", err)
	}
	cleared := 0
	composed := &mocks.MockQuicBaaS{
		ClearCacheFunc: func(context.Context, *service.ClearCacheRequest) (*service.ClearCacheResponse, error) {
			cleared++
			return &service.ClearCacheResponse{}, nil
		},
	}
	module, err := NewServiceModule(func() service.QuicBaaS { return composed }, log)
	if err != nil {
		t.Fatalf("NewServiceModule: %v", err)
	}
	services := capturedServices{}
	module.RegisterGRPC(services)

	roles := authtest.BuiltInRoles(t, qrdbsdk.SystemTenantID)
	authz := rbac.New(roles)
	// The node's interceptor: RBAC on the method's permission, then the module.
	node := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if err := authz.Authorize(ctx, qrdbsdk.IdentityFromContext(ctx), "shared_state", "manage"); err != nil {
			t.Fatalf("the node's RBAC refused the caller, so the module's check was not reached: %v", err)
		}
		return handler(ctx, req)
	}
	clearCache := func(id *qrdbsdk.Identity) error {
		ctx := qrdbsdk.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)
		ctx = qrdbsdk.WithIdentity(ctx, id)
		for _, md := range services["quicbaas.v1.QuicBaaS"].Methods {
			if md.MethodName == "ClearCache" {
				_, err := md.Handler(nil, ctx, func(any) error { return nil }, node)
				return err
			}
		}
		t.Fatal("ClearCache is not registered")
		return nil
	}

	// The seeded Owner, as RBAC sees it: a system-tenant caller whose role grants
	// the permission. The test store seeds no Owner role (it exists only in the
	// standard posture), so a custom role carries the grant.
	owner := authtest.Grant(t, roles, &qrdbsdk.Identity{
		Subject:  "system-owner",
		TenantID: qrdbsdk.SystemTenantID,
	}, "shared_state:manage")
	if err := clearCache(owner); status.Code(err) != codes.PermissionDenied {
		t.Errorf("an Owner who is not the Security Officer cleared the shared cache: %v", err)
	}
	if cleared != 0 {
		t.Errorf("the Owner's call reached the cache")
	}

	so := &qrdbsdk.Identity{
		Subject:  "system-so",
		TenantID: qrdbsdk.SystemTenantID,
		Roles:    []string{qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO)},
	}
	if err := clearCache(so); err != nil {
		t.Errorf("the system Security Officer was refused: %v", err)
	}
	if cleared != 1 {
		t.Errorf("the Security Officer's call cleared the cache %d times, want 1", cleared)
	}
}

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
