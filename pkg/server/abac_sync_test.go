//go:build !integration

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
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// abacTestStorageError is the failure the storage and tenant doubles inject.
type abacTestStorageError struct{}

func (abacTestStorageError) Error() string { return "abac test: storage failure" }

// abacTestTenants is a TenantManager double serving a fixed tenant list.
// Only ListTenants is implemented; the embedded interface is nil, so any
// other call panics and flags an unexpected dependency.
type abacTestTenants struct {
	iam.TenantManager
	tenants []*iam.Tenant
	err     error
}

func (m *abacTestTenants) ListTenants(context.Context, iam.ListOptions) ([]*iam.Tenant, error) {
	return m.tenants, m.err
}

// abacTestPolicies is a PolicyStorage double holding policies per tenant and
// recording which tenants were listed.
type abacTestPolicies struct {
	iam.PolicyStorage
	byTenant    map[string][]*iam.Policy
	err         error
	errByTenant map[string]error
	listed      []string
}

func (s *abacTestPolicies) ListPolicies(_ context.Context, tenantID string, _ iam.ListOptions) ([]*iam.Policy, error) {
	s.listed = append(s.listed, tenantID)
	if s.err != nil {
		return nil, s.err
	}
	if err := s.errByTenant[tenantID]; err != nil {
		return nil, err
	}
	return s.byTenant[tenantID], nil
}

func TestQRDBABACSync_Sync_NoNode(t *testing.T) {
	storage := &abacTestPolicies{}
	sync := newQRDBABACSync(&Server{}, nil, storage)

	err := sync.Sync(context.Background())

	var unavailable *QRDBNodeClientUnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Empty(t, storage.listed, "storage must not be read without a node")
}

func TestQRDBABACSync_Sync_NodeWithoutLiveReload(t *testing.T) {
	s, _ := newABACTestServer(t, false)
	storage := &abacTestPolicies{err: abacTestStorageError{}}
	sync := newQRDBABACSync(s, nil, storage)

	require.NoError(t, sync.Sync(context.Background()))
	assert.Empty(t, storage.listed, "storage must not be read when the node has no reloader")
}

func TestQRDBABACSync_Sync_ReloadsPoliciesIntoNode(t *testing.T) {
	s, node := newABACTestServer(t, true)
	const tenant = "acme"
	storage := &abacTestPolicies{byTenant: map[string][]*iam.Policy{
		tenant: {abacTestPolicy("grant-alice", tenant, "alice", "kv/**", iam.EffectAllow)},
	}}
	tenants := &abacTestTenants{tenants: []*iam.Tenant{{ID: tenant}}}
	sync := newQRDBABACSync(s, tenants, storage)

	ctx := qrdbsdk.ContextWithTenant(context.Background(), tenant)
	identity := &qrdbtransport.Identity{Subject: "alice", TenantID: tenant}
	require.Error(t, node.Client().RBAC().Authorize(ctx, identity, "kv/orders", "read"),
		"alice holds no role, so qrdb must deny before the allow policy is synced")

	require.NoError(t, sync.Sync(context.Background()))

	assert.NoError(t, node.Client().RBAC().Authorize(ctx, identity, "kv/orders", "read"),
		"the synced allow policy must grant alice")
}

func TestQRDBABACSync_Sync_Errors(t *testing.T) {
	invalid := abacTestPolicy("bad", "acme", "mallory", "*", iam.EffectDeny)
	invalid.Kind = "NotAPolicy"

	tests := []struct {
		name    string
		tenants *abacTestTenants
		storage *abacTestPolicies
		wantErr error
	}{
		{
			name:    "tenant listing fails",
			tenants: &abacTestTenants{err: abacTestStorageError{}},
			storage: &abacTestPolicies{},
			wantErr: abacTestStorageError{},
		},
		{
			name:    "policy listing fails",
			tenants: &abacTestTenants{},
			storage: &abacTestPolicies{err: abacTestStorageError{}},
			wantErr: abacTestStorageError{},
		},
		{
			name:    "qrdb rejects an invalid policy",
			tenants: &abacTestTenants{tenants: []*iam.Tenant{{ID: "acme"}}},
			storage: &abacTestPolicies{byTenant: map[string][]*iam.Policy{"acme": {invalid}}},
		},
	}
	s, _ := newABACTestServer(t, true)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := newQRDBABACSync(s, tt.tenants, tt.storage).Sync(context.Background())
			require.Error(t, err)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			}
		})
	}
}

func TestQRDBABACSync_allPolicies(t *testing.T) {
	system := &iam.Policy{Metadata: iam.PolicyMetadata{Name: "sys", Tenant: qrdbsdk.SystemTenantID}}
	acme := &iam.Policy{Metadata: iam.PolicyMetadata{Name: "acme", Tenant: "acme"}}
	globex := &iam.Policy{Metadata: iam.PolicyMetadata{Name: "globex", Tenant: "globex"}}
	byTenant := map[string][]*iam.Policy{
		qrdbsdk.SystemTenantID: {system},
		"acme":                 {acme},
		"globex":               {globex},
	}

	tests := []struct {
		name       string
		tenants    iam.TenantManager
		wantListed []string
		wantNames  []string
	}{
		{
			name:       "no tenant manager reads only the system tenant",
			wantListed: []string{qrdbsdk.SystemTenantID},
			wantNames:  []string{"sys"},
		},
		{
			name: "listed tenants are read once each, system included",
			tenants: &abacTestTenants{tenants: []*iam.Tenant{
				{ID: "acme"}, {ID: "globex"}, {ID: qrdbsdk.SystemTenantID}, {ID: "acme"},
			}},
			wantListed: []string{"acme", "globex", qrdbsdk.SystemTenantID},
			wantNames:  []string{"acme", "globex", "sys"},
		},
		{
			name: "an unfinished tenant is skipped",
			tenants: &abacTestTenants{tenants: []*iam.Tenant{
				{ID: "acme"}, {ID: "globex", Provisioning: &iam.TenantProvisioning{State: iam.TenantProvisioningUnfinished}},
			}},
			wantListed: []string{"acme", qrdbsdk.SystemTenantID},
			wantNames:  []string{"acme", "sys"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storage := &abacTestPolicies{byTenant: byTenant}
			got, _, _, err := newQRDBABACSync(&Server{}, tt.tenants, storage).allPolicies(context.Background())
			require.NoError(t, err)

			names := make([]string, 0, len(got))
			for _, tenant := range got {
				for _, p := range tenant.policies {
					names = append(names, p.Metadata.Name)
				}
			}
			sort.Strings(names)
			sort.Strings(storage.listed)
			want := append([]string(nil), tt.wantListed...)
			sort.Strings(want)
			assert.Equal(t, tt.wantNames, names)
			assert.Equal(t, want, storage.listed)
		})
	}
}

// TestQRDBABACSync_allPolicies_TenantRoutedStorage drives allPolicies over
// storage that routes by the context's tenant, as production does. A reload
// triggered from a tenant-bound context must still read the tenant catalog
// and the system policies in the system namespace, and each tenant's
// policies in that tenant's own namespace.
func TestQRDBABACSync_allPolicies_TenantRoutedStorage(t *testing.T) {
	r := newFakeStoreResolver(qrdbsdk.NewMemoryKVStore())
	r.barrierTenant("acme")
	bs := iam.NewBackendStorage(newTenantRoutingKVStore(r))
	tm := iam.NewDefaultTenantManager(bs)

	sys := tenantctx.WithSystem(context.Background())
	_, err := tm.CreateTenant(sys, iam.CreateTenantOptions{ID: "acme", Name: "Acme"})
	require.NoError(t, err)
	require.NoError(t, bs.CreatePolicy(sys, qrdbsdk.SystemTenantID,
		abacTestPolicy("sys-deny", qrdbsdk.SystemTenantID, "alice", "kv/**", iam.EffectDeny)))

	acmeCtx := tenantctx.WithTenant(context.Background(), "acme")
	require.NoError(t, bs.CreatePolicy(acmeCtx, "acme",
		abacTestPolicy("acme-allow", "acme", "alice", "kv/**", iam.EffectAllow)))

	for name, ctx := range map[string]context.Context{
		"acme-bound context": acmeCtx,
		"unbound context":    context.Background(),
	} {
		t.Run(name, func(t *testing.T) {
			got, _, _, err := newQRDBABACSync(&Server{}, tm, bs).allPolicies(ctx)
			require.NoError(t, err)

			names := make([]string, 0, len(got))
			for _, tenant := range got {
				for _, p := range tenant.policies {
					names = append(names, p.Metadata.Name)
				}
			}
			sort.Strings(names)
			assert.Equal(t, []string{"acme-allow", "sys-deny"}, names)
		})
	}
}

func TestQRDBABACSync_allPolicies_Errors(t *testing.T) {
	tests := []struct {
		name    string
		tenants iam.TenantManager
		storage *abacTestPolicies
	}{
		{name: "tenant listing fails", tenants: &abacTestTenants{err: abacTestStorageError{}}, storage: &abacTestPolicies{}},
		{name: "policy listing fails", storage: &abacTestPolicies{err: abacTestStorageError{}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _, _, err := newQRDBABACSync(&Server{}, tt.tenants, tt.storage).allPolicies(context.Background())
			assert.ErrorIs(t, err, abacTestStorageError{})
			assert.Nil(t, got)
		})
	}
}

// newSealedTenantABACSync returns a sync over tenants acme and globex whose
// acme listing fails with sealedErr, the storage behind it, and a func that
// authorizes alice in a tenant on the node. The system tenant grants alice
// everything, so only the sealed stand-in can deny her.
func newSealedTenantABACSync(t *testing.T, sealedErr error) (*qrdbABACSync, *abacTestPolicies, func(tenant, resource, action string) error) {
	t.Helper()
	s, node := newABACTestServer(t, true)
	storage := &abacTestPolicies{
		byTenant: map[string][]*iam.Policy{
			qrdbsdk.SystemTenantID: {abacTestPolicy("grant-alice", qrdbsdk.SystemTenantID, "alice", "**", iam.EffectAllow)},
		},
		errByTenant: map[string]error{"acme": sealedErr},
	}
	tenants := &abacTestTenants{tenants: []*iam.Tenant{{ID: "acme"}, {ID: "globex"}}}
	authorize := func(tenant, resource, action string) error {
		ctx := qrdbsdk.ContextWithTenant(context.Background(), tenant)
		identity := &qrdbtransport.Identity{Subject: "alice", TenantID: tenant}
		return node.Client().RBAC().Authorize(ctx, identity, resource, action)
	}
	return newQRDBABACSync(s, tenants, storage), storage, authorize
}

func TestQRDBABACSync_Sync_SealedTenantDoesNotStopTheReload(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{"tenant store sealed", qrdbsdk.ErrTenantStoreSealed},
		{"tenant sealed", qrdbsdk.ErrTenantSealed},
		{"wrapped", fmt.Errorf("list: %w", qrdbsdk.ErrTenantStoreSealed)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sync, _, authorize := newSealedTenantABACSync(t, tt.err)

			require.NoError(t, sync.Sync(context.Background()),
				"one sealed tenant must not fail the reload")

			assert.NoError(t, authorize("globex", "kv/orders", "read"),
				"the readable tenant must get the platform-wide allow")
			err := authorize("acme", "kv/orders", "read")
			require.Error(t, err, "the sealed tenant's requests must be denied")
			require.ErrorContains(t, err, sealedTenantDenyPolicyName)
			assert.NoError(t, authorize("acme", "tenant_barrier", "unseal"),
				"the stand-in must not deny the unseal")
			assert.NoError(t, authorize("acme", "tenant_barrier", "status"),
				"the stand-in must not deny the barrier status")
		})
	}
}

func TestQRDBABACSync_Sync_UnsealedTenantLoadsItsPoliciesAgain(t *testing.T) {
	sync, storage, authorize := newSealedTenantABACSync(t, qrdbsdk.ErrTenantStoreSealed)
	require.NoError(t, sync.Sync(context.Background()))
	require.Error(t, authorize("acme", "kv/orders", "read"),
		"the sealed tenant's requests must be denied")

	delete(storage.errByTenant, "acme")
	require.NoError(t, sync.Sync(context.Background()))

	assert.NoError(t, authorize("acme", "kv/orders", "read"),
		"the stand-in must be gone once the tenant's policies can be read")
}

func TestQRDBABACSync_allPolicies_SealedSystemTenantIsAnError(t *testing.T) {
	storage := &abacTestPolicies{
		byTenant: map[string][]*iam.Policy{
			"globex": {abacTestPolicy("globex-kv", "globex", "alice", "kv/**", iam.EffectAllow)},
		},
		errByTenant: map[string]error{
			qrdbsdk.SystemTenantID: qrdbsdk.ErrTenantStoreSealed,
			"acme":                 qrdbsdk.ErrTenantStoreSealed,
		},
	}
	tenants := &abacTestTenants{tenants: []*iam.Tenant{{ID: "acme"}, {ID: "globex"}}}

	got, sealed, _, err := newQRDBABACSync(nil, tenants, storage).allPolicies(context.Background())

	require.ErrorIs(t, err, qrdbsdk.ErrTenantStoreSealed)
	assert.Nil(t, got)
	assert.Nil(t, sealed)
}

func TestQRDBABACSync_allPolicies_ReportsSealedTenantsSorted(t *testing.T) {
	storage := &abacTestPolicies{
		byTenant: map[string][]*iam.Policy{
			qrdbsdk.SystemTenantID: {abacTestPolicy("platform", qrdbsdk.SystemTenantID, "alice", "**", iam.EffectAllow)},
			"globex":               {abacTestPolicy("globex-kv", "globex", "alice", "kv/**", iam.EffectAllow)},
			"acme":                 {abacTestPolicy("acme-kv", "acme", "alice", "kv/**", iam.EffectAllow)},
		},
		errByTenant: map[string]error{
			"zeta": qrdbsdk.ErrTenantStoreSealed,
			"acme": qrdbsdk.ErrTenantSealed,
		},
	}
	tenants := &abacTestTenants{tenants: []*iam.Tenant{{ID: "zeta"}, {ID: "globex"}, {ID: "acme"}}}

	got, sealed, _, err := newQRDBABACSync(nil, tenants, storage).allPolicies(context.Background())

	require.NoError(t, err)
	names := make([]string, 0, len(got))
	for _, tenant := range got {
		for _, p := range tenant.policies {
			names = append(names, p.Metadata.Name)
		}
	}
	sort.Strings(names)
	assert.Equal(t, []string{"globex-kv", "platform"}, names)
	assert.Equal(t, []string{"acme", "zeta"}, sealed)
}

// newDeletingTenantABACSync is newSealedTenantABACSync with acme marked state
// and its stored policies readable.
func newDeletingTenantABACSync(t *testing.T, state string) (*qrdbABACSync, *abacTestPolicies, func(tenant, resource, action string) error) {
	t.Helper()
	sync, storage, authorize := newSealedTenantABACSync(t, nil)
	sync.tenantManager = &abacTestTenants{tenants: []*iam.Tenant{
		{ID: "acme", Provisioning: &iam.TenantProvisioning{State: state}}, {ID: "globex"},
	}}
	return sync, storage, authorize
}

func TestQRDBABACSync_Sync_DeletingTenantKeepsItsStoredDenies(t *testing.T) {
	sync, storage, authorize := newDeletingTenantABACSync(t, iam.TenantProvisioningDeleting)
	storage.byTenant["acme"] = []*iam.Policy{abacTestPolicy("deny-orders", "acme", "alice", "kv/orders", iam.EffectDeny)}

	require.NoError(t, sync.Sync(context.Background()))

	require.ErrorContains(t, authorize("acme", "kv/orders", "read"), "deny-orders",
		"a stored deny must hold until the tenant is gone")
	assert.NoError(t, authorize("acme", "kv/other", "read"), "only the stored denies must apply")
	assert.NoError(t, authorize("globex", "kv/orders", "read"))
}

// Whatever keeps the policies of an emptied tenant from being loaded, the
// stand-in denies every request in it but the ones that finish the deletion,
// and the other tenants' policies load.
func TestQRDBABACSync_Sync_DeletingTenantStandIn(t *testing.T) {
	invalid := abacTestPolicy("bad", "acme", "mallory", "kv/**", iam.EffectDeny)
	invalid.Kind = "NotAPolicy"
	nested := abacTestPolicy("nested", "acme", "mallory", "kv/**", iam.EffectDeny)
	nested.Spec.Rules[0].When = []iam.Condition{{Not: &iam.Condition{Expression: "action == 'read'"}}}

	tests := []struct {
		name   string
		err    error
		stored []*iam.Policy
	}{
		{name: "store sealed", err: qrdbsdk.ErrTenantStoreSealed},
		{name: "engine tenant gone", err: qrdbsdk.ErrTenantMissing},
		{name: "storage failure", err: abacTestStorageError{}},
		{name: "a policy does not convert", stored: []*iam.Policy{nested}},
		{name: "the engine rejects a policy", stored: []*iam.Policy{invalid}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sync, storage, authorize := newDeletingTenantABACSync(t, iam.TenantProvisioningDeleting)
			tenants := abacDeletingTenants("acme")
			tenants.emptied["acme"] = true
			sync.tenantManager = tenants
			storage.errByTenant["acme"] = tt.err
			storage.byTenant["acme"] = tt.stored
			storage.byTenant["globex"] = []*iam.Policy{abacTestPolicy("globex-deny", "globex", "alice", "kv/orders", iam.EffectDeny)}

			require.NoError(t, sync.Sync(context.Background()), "a deleting tenant must not fail the reload")

			for _, open := range [][2]string{{"tenants", "delete"}, {"tenant_barrier", "status"}, {"tenant_barrier", "unseal"}} {
				assert.NoError(t, authorize("acme", open[0], open[1]), "the stand-in must not deny %s %s", open[0], open[1])
			}
			for _, denied := range [][2]string{
				{"tenants", "read"}, {"tenants", "create"}, {"tenants", "update"}, {"users", "delete"},
				{"tenants", ""}, {"tenants", "d"}, {"tenants", "delet"}, {"tenants", "deletes"}, {"tenants", "Delete"},
				{"tenants", "delete*"}, {"tenants", "delete:all"}, {"tenants", "*"}, {"tenants", "d\u00e9lete"},
				{"kv/orders", "read"}, {"kv/orders", "delete"}, {"tenants/acme", "delete"},
			} {
				require.ErrorContains(t, authorize("acme", denied[0], denied[1]), deletingTenantDenyPolicyName,
					"the stand-in must deny %s %s", denied[0], denied[1])
			}
			require.ErrorContains(t, authorize("globex", "kv/orders", "read"), "globex-deny")
			assert.NoError(t, authorize("globex", "kv/other", "read"))
		})
	}
}

// The stand-in of a deleting tenant grants nothing: what it leaves open needs
// a grant from elsewhere.
func TestQRDBABACSync_Sync_DeletingTenantStandInGrantsNothing(t *testing.T) {
	sync, storage, authorize := newDeletingTenantABACSync(t, iam.TenantProvisioningDeleting)
	tenants := abacDeletingTenants("acme")
	tenants.emptied["acme"] = true
	sync.tenantManager = tenants
	storage.errByTenant["acme"] = abacTestStorageError{}
	storage.byTenant[qrdbsdk.SystemTenantID] = nil
	require.NoError(t, sync.Sync(context.Background()))
	require.Error(t, authorize("acme", "tenants", "delete"))
	require.Error(t, authorize("acme", "tenant_barrier", "status"))
}

// abacEmptiedTenants is abacTestTenants that also answers TenantEmptied.
type abacEmptiedTenants struct {
	abacTestTenants
	emptied    map[string]bool
	emptiedErr error
}

func (m *abacEmptiedTenants) TenantEmptied(_ context.Context, id string) (bool, error) {
	if m.emptiedErr != nil {
		return false, m.emptiedErr
	}
	return m.emptied[id], nil
}

// abacDeletingTenants lists globex as live and each of ids as being deleted.
func abacDeletingTenants(ids ...string) *abacEmptiedTenants {
	m := &abacEmptiedTenants{emptied: map[string]bool{}}
	m.tenants = []*iam.Tenant{{ID: "globex"}}
	for _, id := range ids {
		m.tenants = append(m.tenants, &iam.Tenant{ID: id, Provisioning: &iam.TenantProvisioning{State: iam.TenantProvisioningDeleting}})
	}
	return m
}

// abacRefusedPolicy converts, and the engine refuses it.
func abacRefusedPolicy(tenant string) *iam.Policy {
	p := abacTestPolicy("refused", tenant, "mallory", "kv/**", iam.EffectDeny)
	p.Kind = "NotAPolicy"
	return p
}

// What the engine refuses in one deleting tenant does not touch the denies of
// another one, whatever their order, and the faulty one keeps the denies that
// were enforced for it. Without any, everything in it is denied.
func TestQRDBABACSync_Sync_DeletingTenantsDoNotShareAFault(t *testing.T) {
	for _, order := range [][]string{{"acme", "initech"}, {"initech", "acme"}} {
		for _, remembered := range []bool{true, false} {
			t.Run(fmt.Sprintf("%v remembered=%t", order, remembered), func(t *testing.T) {
				sync, storage, authorize := newSealedTenantABACSync(t, nil)
				sync.tenantManager = abacDeletingTenants(order...)
				storage.byTenant["initech"] = []*iam.Policy{
					abacTestPolicy("keep-sealed", "initech", "alice", "tenant_barrier", iam.EffectDeny),
					abacTestPolicy("keep-tenant", "initech", "alice", "tenants", iam.EffectDeny),
				}
				if remembered {
					storage.byTenant["acme"] = []*iam.Policy{abacTestPolicy("acme-barrier", "acme", "alice", "tenant_barrier", iam.EffectDeny)}
					require.NoError(t, sync.Sync(context.Background()))
				}
				storage.byTenant["acme"] = []*iam.Policy{abacRefusedPolicy("acme")}

				// The second sync has only the remembered policies to go by.
				for range 2 {
					require.NoError(t, sync.Sync(context.Background()))

					require.ErrorContains(t, authorize("initech", "tenant_barrier", "unseal"), "keep-sealed")
					require.ErrorContains(t, authorize("initech", "tenants", "delete"), "keep-tenant")
					assert.NoError(t, authorize("initech", "kv/orders", "read"), "only its stored denies must apply")
					assert.NoError(t, authorize("globex", "kv/orders", "read"))
					if remembered {
						require.ErrorContains(t, authorize("acme", "tenant_barrier", "unseal"), "acme-barrier")
						assert.NoError(t, authorize("acme", "kv/orders", "read"))
						continue
					}
					for _, denied := range [][2]string{{"tenant_barrier", "unseal"}, {"tenants", "delete"}, {"kv/orders", "read"}} {
						require.Error(t, authorize("acme", denied[0], denied[1]), "%s %s", denied[0], denied[1])
					}
				}
			})
		}
	}
}

// A deleting tenant whose policies can no longer be loaded keeps the ones that
// were enforced for it while it was live, whatever the reason.
func TestQRDBABACSync_Sync_DeletingTenantKeepsRememberedDenies(t *testing.T) {
	nested := abacTestPolicy("nested", "acme", "mallory", "kv/**", iam.EffectDeny)
	nested.Spec.Rules[0].When = []iam.Condition{{Not: &iam.Condition{Expression: "action == 'read'"}}}
	tests := []struct {
		name   string
		err    error
		stored []*iam.Policy
	}{
		{name: "store sealed", err: qrdbsdk.ErrTenantStoreSealed},
		{name: "storage failure", err: abacTestStorageError{}},
		{name: "a policy does not convert", stored: []*iam.Policy{nested}},
		{name: "the engine rejects a policy", stored: []*iam.Policy{abacRefusedPolicy("acme")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sync, storage, authorize := newSealedTenantABACSync(t, nil)
			storage.byTenant["acme"] = []*iam.Policy{abacTestPolicy("acme-barrier", "acme", "alice", "tenant_barrier", iam.EffectDeny)}
			require.NoError(t, sync.Sync(context.Background()))

			sync.tenantManager = abacDeletingTenants("acme")
			storage.errByTenant["acme"] = tt.err
			storage.byTenant["acme"] = tt.stored
			require.NoError(t, sync.Sync(context.Background()))

			require.ErrorContains(t, authorize("acme", "tenant_barrier", "unseal"), "acme-barrier")
			assert.NoError(t, authorize("acme", "tenants", "delete"), "the DELETE that nothing denied must be repeatable")
		})
	}
}

// Nothing remembered outlives its tenant: a later tenant of the same ID starts
// without the denies of the one before.
func TestQRDBABACSync_Sync_ForgetsATenantThatIsGone(t *testing.T) {
	sync, storage, authorize := newSealedTenantABACSync(t, nil)
	storage.byTenant["acme"] = []*iam.Policy{abacTestPolicy("old-deny", "acme", "alice", "kv/orders", iam.EffectDeny)}
	require.NoError(t, sync.Sync(context.Background()))
	sync.tenantManager = abacDeletingTenants()
	require.NoError(t, sync.Sync(context.Background()))

	sync.tenantManager = abacDeletingTenants("acme")
	storage.errByTenant["acme"] = abacTestStorageError{}
	require.NoError(t, sync.Sync(context.Background()))

	err := authorize("acme", "kv/orders", "read")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "old-deny")
	require.Error(t, authorize("acme", "tenants", "delete"))
}

// A fault in a tenant that is not being deleted leaves the set in force as it
// was, the policies of the deleting tenants included.
func TestQRDBABACSync_Sync_LiveFaultLeavesTheOldSet(t *testing.T) {
	sync, storage, authorize := newSealedTenantABACSync(t, nil)
	sync.tenantManager = abacDeletingTenants("acme")
	storage.byTenant["acme"] = []*iam.Policy{abacTestPolicy("acme-deny", "acme", "alice", "kv/orders", iam.EffectDeny)}
	storage.byTenant["globex"] = []*iam.Policy{abacTestPolicy("globex-deny", "globex", "alice", "kv/orders", iam.EffectDeny)}
	require.NoError(t, sync.Sync(context.Background()))
	attribution := sync.server.abacAllowAttribution.Load()

	storage.byTenant["globex"] = []*iam.Policy{abacRefusedPolicy("globex")}
	storage.byTenant["acme"] = nil
	require.Error(t, sync.Sync(context.Background()))

	requireOld := func() {
		t.Helper()
		require.ErrorContains(t, authorize("globex", "kv/orders", "read"), "globex-deny")
		require.ErrorContains(t, authorize("acme", "kv/orders", "read"), "acme-deny")
		assert.NoError(t, authorize("acme", "kv/other", "read"))
		assert.Same(t, attribution, sync.server.abacAllowAttribution.Load())
	}
	requireOld()

	// The refused set was not remembered either.
	storage.byTenant["globex"] = nil
	storage.errByTenant["acme"] = abacTestStorageError{}
	require.NoError(t, sync.Sync(context.Background()))
	require.ErrorContains(t, authorize("acme", "kv/orders", "read"), "acme-deny")
}

// Before the DELETE has emptied the tenant, its unknown policies may hold a
// deny on anything: only the barrier of a sealed one stays open.
func TestQRDBABACSync_Sync_DeletingTenantNotEmptied(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		stored      []*iam.Policy
		emptiedErr  error
		noReader    bool
		wantPolicy  string
		barrierOpen bool
	}{
		{name: "store sealed", err: qrdbsdk.ErrTenantStoreSealed, wantPolicy: sealedTenantDenyPolicyName, barrierOpen: true},
		{name: "engine tenant gone", err: qrdbsdk.ErrTenantMissing, wantPolicy: unloadedTenantDenyPolicyName},
		{name: "storage failure", err: abacTestStorageError{}, wantPolicy: unloadedTenantDenyPolicyName},
		{name: "the engine rejects a policy", stored: []*iam.Policy{abacRefusedPolicy("acme")}, wantPolicy: unloadedTenantDenyPolicyName},
		{name: "the mark cannot be read", err: abacTestStorageError{}, emptiedErr: abacTestStorageError{}, wantPolicy: unloadedTenantDenyPolicyName},
		{name: "no reader of the mark", err: abacTestStorageError{}, noReader: true, wantPolicy: unloadedTenantDenyPolicyName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sync, storage, authorize := newDeletingTenantABACSync(t, iam.TenantProvisioningDeleting)
			if !tt.noReader {
				tenants := abacDeletingTenants("acme")
				tenants.emptiedErr = tt.emptiedErr
				sync.tenantManager = tenants
			}
			storage.errByTenant["acme"] = tt.err
			storage.byTenant["acme"] = tt.stored

			require.NoError(t, sync.Sync(context.Background()))

			for _, denied := range [][2]string{{"tenants", "delete"}, {"tenants", "read"}, {"kv/orders", "read"}} {
				require.ErrorContains(t, authorize("acme", denied[0], denied[1]), tt.wantPolicy, "%s %s", denied[0], denied[1])
			}
			if tt.barrierOpen {
				assert.NoError(t, authorize("acme", "tenant_barrier", "unseal"))
			} else {
				require.ErrorContains(t, authorize("acme", "tenant_barrier", "unseal"), tt.wantPolicy)
			}
			assert.NoError(t, authorize("globex", "kv/orders", "read"))
		})
	}
}

// Until a deleting tenant is decided, each set that the engine takes denies
// everything in it. The set that is returned is the last one taken.
func TestABACLoad_UndecidedTenantsStayDenied(t *testing.T) {
	policy := func(name, tenant string) *qrdbsdk.ABACPolicy {
		return &qrdbsdk.ABACPolicy{Metadata: qrdbsdk.ABACPolicyMetadata{Name: name, Tenant: tenant}}
	}
	own := func(name, tenant string) abacChoice {
		return abacChoice{policies: []*qrdbsdk.ABACPolicy{policy(name, tenant)}}
	}
	standIn := func(name, tenant string) abacChoice {
		c := own(name, tenant)
		c.standIn = true
		return c
	}
	var taken [][]string
	load := &abacLoad{
		reload: func(set []*qrdbsdk.ABACPolicy) error {
			names := make([]string, 0, len(set))
			for _, p := range set {
				if p.Metadata.Name == "refused" {
					return errors.New("refused")
				}
				names = append(names, p.Metadata.Tenant+"/"+p.Metadata.Name)
			}
			taken = append(taken, names)
			return nil
		},
		others: []*qrdbsdk.ABACPolicy{policy("live", "globex")},
		deleting: []abacTenantChoices{
			{tenantID: "a", choices: []abacChoice{own("refused", "a"), own("last", "a"), standIn("stand-in", "a")}},
			{tenantID: "b", choices: []abacChoice{own("refused", "b"), standIn("refused", "b")}},
			{tenantID: "c", choices: []abacChoice{own("stored", "c"), standIn("stand-in", "c")}},
		},
		own: map[string][]*qrdbsdk.ABACPolicy{},
	}

	set, err := load.run()

	require.NoError(t, err)
	deny := "/" + unloadedTenantDenyPolicyName
	assert.Equal(t, [][]string{
		{"globex/live", "a" + deny, "b" + deny, "c" + deny},
		{"globex/live", "a/last", "b" + deny, "c" + deny},
		{"globex/live", "a/last", "b" + deny, "c/stored"},
	}, taken)
	got := make([]string, 0, len(set))
	for _, p := range set {
		got = append(got, p.Metadata.Tenant+"/"+p.Metadata.Name)
	}
	assert.Equal(t, taken[len(taken)-1], got)
	assert.Contains(t, load.own, "a")
	assert.Contains(t, load.own, "c")
	assert.NotContains(t, load.own, "b", "a stand-in is never remembered")
}

func TestQRDBABACSync_allPolicies_SkipsOnlyCreations(t *testing.T) {
	storage := &abacTestPolicies{}
	tenants := &abacTestTenants{tenants: []*iam.Tenant{
		{ID: "started", Provisioning: &iam.TenantProvisioning{State: iam.TenantProvisioningUnfinished}},
		{ID: "undone", Provisioning: &iam.TenantProvisioning{State: iam.TenantProvisioningRollingBack}},
		{ID: "leaving", Provisioning: &iam.TenantProvisioning{State: iam.TenantProvisioningDeleting}},
	}}
	_, _, deleting, err := newQRDBABACSync(nil, tenants, storage).allPolicies(context.Background())
	require.NoError(t, err)
	require.Len(t, deleting, 1)
	assert.Equal(t, "leaving", deleting[0].tenantID)
	sort.Strings(storage.listed)
	want := []string{"leaving", qrdbsdk.SystemTenantID}
	sort.Strings(want)
	assert.Equal(t, want, storage.listed)
}

func TestServer_ABACResyncsWhenATenantIsUnsealed(t *testing.T) {
	tests := []struct {
		name    string
		syncErr error
	}{
		{"sync succeeds", nil},
		{"sync fails", errors.New("reload refused")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &Server{}
			calls := 0
			s.resyncABACOnTenantUnseal(func(context.Context) error {
				calls++
				return tt.syncErr
			})

			barrier := service.NewTenantBarrierService(unsealingTenantClient{}, service.WithTenantUnsealHooks(&s.tenantUnsealHooks))
			require.NoError(t, barrier.TenantBarrierUnseal(tenantAdminCtx("acme"), "acme", []byte("key")),
				"a failed policy sync must not fail the unseal")

			assert.Equal(t, 1, calls)
		})
	}
}

func TestPolicyToABAC(t *testing.T) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	updated := created.Add(time.Hour)
	in := &iam.Policy{
		APIVersion: "abac.qrdb.io/v1",
		Kind:       "Policy",
		Metadata: iam.PolicyMetadata{
			Name:        "office-hours",
			Tenant:      "acme",
			Description: "reads only in office hours",
			Labels:      map[string]string{"team": "ops"},
			Priority:    7,
			Created:     created,
			Updated:     updated,
		},
		Spec: iam.PolicySpec{
			Subjects: iam.SubjectSelector{
				Users:         []string{"alice"},
				Groups:        []string{"ops"},
				Roles:         []string{"reader"},
				Services:      []string{"billing"},
				Match:         map[string]interface{}{"department": "ops"},
				Authenticated: true,
				Any:           true,
			},
			Variables: map[string]string{"open": "9"},
			Rules: []iam.Rule{{
				Name:      "allow-read",
				Effect:    iam.EffectAllow,
				Priority:  3,
				Actions:   []string{"read"},
				Resources: []string{"kv/*"},
				When:      []iam.Condition{{Expression: "hour >= 9"}},
				Unless:    []iam.Condition{{Expression: "holiday"}},
			}},
		},
	}

	want := &qrdbsdk.ABACPolicy{
		APIVersion: "abac.qrdb.io/v1",
		Kind:       "Policy",
		Metadata: qrdbsdk.ABACPolicyMetadata{
			Name:        "office-hours",
			Tenant:      "acme",
			Description: "reads only in office hours",
			Labels:      map[string]string{"team": "ops"},
			Priority:    7,
			Created:     created,
			Updated:     updated,
		},
		Spec: qrdbsdk.ABACPolicySpec{
			Subjects: qrdbsdk.ABACSubjectSelector{
				Users:         []string{"alice"},
				Groups:        []string{"ops"},
				Roles:         []string{"reader"},
				Services:      []string{"billing"},
				Match:         map[string]interface{}{"department": "ops"},
				Authenticated: true,
				Any:           true,
			},
			Variables: map[string]string{"open": "9"},
			Rules: []qrdbsdk.ABACRule{{
				Name:      "allow-read",
				Effect:    qrdbsdk.ABACEffectAllow,
				Priority:  3,
				Actions:   []string{"read"},
				Resources: []string{"kv/*"},
				When:      []qrdbsdk.ABACCondition{{Expression: "hour >= 9"}},
				Unless:    []qrdbsdk.ABACCondition{{Expression: "holiday"}},
			}},
		},
	}

	got, err := policyToABAC(in)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestPolicyToABAC_NilAndEmpty(t *testing.T) {
	none, err := policyToABAC(nil)
	require.NoError(t, err)
	assert.Nil(t, none)

	got, err := policyToABAC(&iam.Policy{})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.NotNil(t, got.Spec.Rules, "rules must be an empty slice, not nil")
	assert.Empty(t, got.Spec.Rules)
}

func TestConditionsToABAC(t *testing.T) {
	tests := []struct {
		name  string
		conds []iam.Condition
		want  []qrdbsdk.ABACCondition
	}{
		{name: "nil", conds: nil, want: nil},
		{name: "empty", conds: []iam.Condition{}, want: nil},
		{
			name:  "expressions keep their order",
			conds: []iam.Condition{{Expression: "a"}, {Expression: "b"}},
			want:  []qrdbsdk.ABACCondition{{Expression: "a"}, {Expression: "b"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := conditionsToABAC("when", tt.conds)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func nestedConditionPolicy(nested iam.Condition) *iam.Policy {
	return &iam.Policy{
		Metadata: iam.PolicyMetadata{Name: "p1", Tenant: "t1"},
		Spec: iam.PolicySpec{Rules: []iam.Rule{{
			Name:      "r1",
			Effect:    iam.EffectAllow,
			Actions:   []string{"read"},
			Resources: []string{"*"},
			Unless:    []iam.Condition{{Expression: "x == 1"}, nested},
		}}},
	}
}

func requireNestedConditionError(t *testing.T, err error, field string, index int) {
	t.Helper()
	var nested *iam.NestedConditionError
	if !errors.As(err, &nested) {
		t.Fatalf("expected iam.NestedConditionError, got %T: %v", err, err)
	}
	if nested.Field != field || nested.Index != index {
		t.Errorf("got %s[%d], want %s[%d]", nested.Field, nested.Index, field, index)
	}
}

func TestConditionsToABAC_Flat(t *testing.T) {
	got, err := conditionsToABAC("when", []iam.Condition{{Expression: "a == 1"}, {Expression: "b and not c"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 2 || got[0].Expression != "a == 1" || got[1].Expression != "b and not c" {
		t.Errorf("converted conditions = %+v", got)
	}

	empty, err := conditionsToABAC("when", nil)
	if err != nil || empty != nil {
		t.Errorf("empty conditions: got %+v, %v", empty, err)
	}
}

func TestConditionsToABAC_NestedRefused(t *testing.T) {
	cases := map[string]iam.Condition{
		"and": {And: []iam.Condition{{Expression: "a == 1"}}},
		"or":  {Or: []iam.Condition{{Expression: "a == 1"}}},
		"not": {Not: &iam.Condition{Expression: "a == 1"}},
	}
	for name, nested := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := conditionsToABAC("when", []iam.Condition{nested})
			requireNestedConditionError(t, err, "when", 0)
			if got != nil {
				t.Errorf("refused conversion returned conditions: %+v", got)
			}
		})
	}
}

func TestPolicyToABAC_NestedRefused(t *testing.T) {
	got, err := policyToABAC(nestedConditionPolicy(iam.Condition{Not: &iam.Condition{Expression: "a == 1"}}))
	requireNestedConditionError(t, err, "unless", 1)
	if got != nil {
		t.Errorf("refused conversion returned a policy: %+v", got)
	}
}

func TestPolicyToABAC_FlatConverted(t *testing.T) {
	got, err := policyToABAC(nestedConditionPolicy(iam.Condition{Expression: "y == 2"}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	unless := got.Spec.Rules[0].Unless
	if len(unless) != 2 || unless[1].Expression != "y == 2" {
		t.Errorf("converted unless = %+v", unless)
	}
}

func TestQRDBPolicySimulator_NestedRefused(t *testing.T) {
	policy := nestedConditionPolicy(iam.Condition{Or: []iam.Condition{{Expression: "a == 1"}}})
	resp, err := newQRDBPolicySimulator().Simulate(context.Background(), policy, &iam.CheckRequest{})
	requireNestedConditionError(t, err, "unless", 1)
	if resp != nil {
		t.Errorf("refused simulation returned a response: %+v", resp)
	}
}

// TestQRDBPolicySimulator_EmptyWhenCondition records what go-qrdb does with a
// condition that has no expression: the shape a YAML block with an unknown
// key (all:, any:, none:) decoded to before ParsePolicyYAML became strict.
// go-qrdb refuses to compile it. A block that set an expression beside the
// unknown key compiled, without the dropped part, which is why the decode
// is strict.
func TestQRDBPolicySimulator_EmptyWhenCondition(t *testing.T) {
	policy := &iam.Policy{
		APIVersion: iam.PolicyYAMLAPIVersion,
		Kind:       "Policy",
		Metadata:   iam.PolicyMetadata{Name: "p1", Tenant: "t1"},
		Spec: iam.PolicySpec{Rules: []iam.Rule{{
			Name:      "r1",
			Effect:    iam.EffectAllow,
			Actions:   []string{"read"},
			Resources: []string{"*"},
			When:      []iam.Condition{{}},
		}}},
	}
	resp, err := newQRDBPolicySimulator().Simulate(context.Background(), policy,
		&iam.CheckRequest{Resource: "doc", Action: "read"})
	if err == nil || resp != nil {
		t.Fatalf("Simulate() = %+v, %v; want go-qrdb to refuse the empty expression", resp, err)
	}
}
