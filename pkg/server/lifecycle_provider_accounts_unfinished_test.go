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

package server

import (
	"context"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// accountsBoot runs the boot pass on a server whose IAM holds tenants and
// whose native directory lists native.
func accountsBoot(t *testing.T, tenants iam.TenantManager, native ...string) (*Server, orchestration.AccountStore) {
	t.Helper()
	s := agentsTestServer(t, nil)
	s.iamComponents = &iamComponents{tenantManager: tenants}
	directory := &nativeTenantDirectory{}
	for _, id := range native {
		if _, err := directory.CreateTenant(context.Background(), id, "", ""); err != nil {
			t.Fatalf("native CreateTenant(%s): %v", id, err)
		}
	}
	s.tenantUnsealRouter = s.newNodeTenantRouter(func() qrdbsdk.ServiceTenantServicer { return directory })
	store := orchestration.NewInMemoryAccountStore()
	s.seedDefaultProviderAccounts(context.Background(), store, providerAccountsRegistry(t))
	return s, store
}

func assertNoAccounts(t *testing.T, store orchestration.AccountStore, tenantID string) {
	t.Helper()
	if got := tenantProviderAccounts(t, store, tenantID); len(got) != 0 {
		t.Fatalf("tenant %s has accounts %v, want none", tenantID, got)
	}
}

// TestSeedDefaultProviderAccounts_LeavesOutAnUnfinishedTenant: the native
// directory lists a tenant from the middle of its creation. Its accounts come
// with its created hook, once the creation has finished.
func TestSeedDefaultProviderAccounts_LeavesOutAnUnfinishedTenant(t *testing.T) {
	storage := iam.NewMemoryStorage()
	for _, tenant := range []*iam.Tenant{
		{ID: "acme", Name: "Acme", Provisioning: &iam.TenantProvisioning{}},
		{ID: "initech", Name: "Initech"},
	} {
		if err := storage.CreateTenant(context.Background(), tenant); err != nil {
			t.Fatalf("CreateTenant(%s): %v", tenant.ID, err)
		}
	}

	s, store := accountsBoot(t, iam.NewDefaultTenantManager(storage), "acme", "globex")

	assertNoAccounts(t, store, "acme")
	assertSeededDefaults(t, store, orchestration.SystemTenantID)
	assertSeededDefaults(t, store, "initech")
	assertSeededDefaults(t, store, "globex")

	s.tenantCreatedHooks.TenantCreated(context.Background(), "acme")
	unsealTenant(t, s, "acme")
	assertNoAccounts(t, store, "acme")

	// An update keeps the stored mark, so the finished record replaces it.
	if err := storage.DeleteTenant(context.Background(), "acme"); err != nil {
		t.Fatalf("remove the unfinished acme: %v", err)
	}
	if err := storage.CreateTenant(context.Background(), &iam.Tenant{ID: "acme", Name: "Acme"}); err != nil {
		t.Fatalf("finish acme: %v", err)
	}
	s.tenantCreatedHooks.TenantCreated(context.Background(), "acme")
	assertSeededDefaults(t, store, "acme")
}

// unsealTenant unseals the barrier of tenantID through the hooked facade.
func unsealTenant(t *testing.T, s *Server, tenantID string) {
	t.Helper()
	barrier := service.NewTenantBarrierService(unsealingTenantClient{}, service.WithTenantUnsealHooks(&s.tenantUnsealHooks))
	if err := barrier.TenantBarrierUnseal(tenantAdminCtx(tenantID), tenantID, []byte("key")); err != nil {
		t.Fatalf("unseal %s: %v", tenantID, err)
	}
}

// midCreation is a role seeder that runs during in the middle of a creation,
// while the tenant's record is unfinished.
type midCreation struct {
	iam.TenantRoleSeeder

	during func(tenantID string)
}

func (m midCreation) SeedBuiltInRoles(_ context.Context, tenantID string) error {
	m.during(tenantID)
	return nil
}

// engineNames is an engine tenant directory by name. With it the tenant
// manager marks the record of a creation until it has finished.
type engineNames struct {
	iam.QRDBTenantProvisioner

	names map[string]string
}

func (e engineNames) CreateTenant(_ context.Context, id, name, _ string) error {
	e.names[id] = name
	return nil
}

func (e engineNames) EngineTenant(_ context.Context, id string) (string, bool, error) {
	name, live := e.names[id]
	return name, live, nil
}

func (e engineNames) RenameEngineTenant(_ context.Context, id, name string) error {
	e.names[id] = name
	return nil
}

// TestSeedDefaultProviderAccounts_WaitsForTheCreatedNotification: an unseal
// and a native created notification that arrive while the IAM tenant manager
// still creates the tenant seed nothing. The manager's own notification comes
// after the record is finished, and seeds.
func TestSeedDefaultProviderAccounts_WaitsForTheCreatedNotification(t *testing.T) {
	manager := iam.NewDefaultTenantManager(iam.NewMemoryStorage())
	manager.SetQRDBTenantProvisioner(engineNames{names: map[string]string{}})
	s, store := accountsBoot(t, manager)
	manager.AddCreatedObserver(&s.tenantCreatedHooks)
	var reached bool
	manager.SetRoleSeeder(midCreation{during: func(tenantID string) {
		reached = true
		s.tenantCreatedHooks.TenantCreated(context.Background(), tenantID)
		unsealTenant(t, s, tenantID)
		assertNoAccounts(t, store, tenantID)
	}})

	if _, err := manager.CreateTenant(context.Background(), iam.CreateTenantOptions{ID: "acme", Name: "Acme"}); err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	if !reached {
		t.Fatal("the hooks did not run during the creation")
	}
	assertSeededDefaults(t, store, "acme")
}

// unreadableTenants is a tenant manager whose records cannot be read.
type unreadableTenants struct{ iam.TenantManager }

func (unreadableTenants) ListTenants(context.Context, iam.ListOptions) ([]*iam.Tenant, error) {
	return nil, nil
}

func (unreadableTenants) GetTenant(context.Context, string) (*iam.Tenant, error) {
	return nil, errors.New("tenant catalog unavailable")
}

// TestSeedDefaultProviderAccounts_SkipsATenantWhoseRecordCannotBeRead: it may
// be unfinished. The system tenant is never looked up.
func TestSeedDefaultProviderAccounts_SkipsATenantWhoseRecordCannotBeRead(t *testing.T) {
	s, store := accountsBoot(t, unreadableTenants{}, "acme")
	s.tenantCreatedHooks.TenantCreated(context.Background(), "acme")

	assertSeededDefaults(t, store, orchestration.SystemTenantID)
	assertNoAccounts(t, store, "acme")
}

// TestSeedDefaultProviderAccounts_ReachesANativeTenantIAMCannotHold: an ID
// that IAM refuses can have no IAM record, so its tenant is a native one.
func TestSeedDefaultProviderAccounts_ReachesANativeTenantIAMCannotHold(t *testing.T) {
	_, store := accountsBoot(t, iam.NewDefaultTenantManager(iam.NewMemoryStorage()), "Acme_Labs")

	assertSeededDefaults(t, store, "Acme_Labs")
}

// unlistedTenants is a tenant manager whose listing fails.
type unlistedTenants struct{ iam.TenantManager }

func (unlistedTenants) ListTenants(context.Context, iam.ListOptions) ([]*iam.Tenant, error) {
	return nil, errors.New("tenant catalog unavailable")
}

// TestSeedDefaultProviderAccounts_FailedIAMListingSeedsTheSystemTenantOnly:
// without the IAM records an unfinished native tenant looks like any other.
func TestSeedDefaultProviderAccounts_FailedIAMListingSeedsTheSystemTenantOnly(t *testing.T) {
	_, store := accountsBoot(t, unlistedTenants{}, "acme")

	assertSeededDefaults(t, store, orchestration.SystemTenantID)
	assertNoAccounts(t, store, "acme")
}
