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

	qrdbtenant "github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// accountsBoot runs the boot pass on a server whose IAM holds tenants and
// whose native directory lists native.
func accountsBoot(t *testing.T, tenants iam.TenantManager, native ...string) (*Server, orchestration.AccountStore) {
	t.Helper()
	s := agentsTestServer(t, nil)
	s.iamComponents = &iamComponents{tenantManager: tenants}
	directory := &nativeTenantDirectory{}
	for _, id := range native {
		directory.tenants = append(directory.tenants, qrdbtenant.TenantInfo{ID: id})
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
	assertSeededDefaults(t, store, "acme")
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
