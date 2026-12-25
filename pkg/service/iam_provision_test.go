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

package service

import (
	"context"
	stderrors "errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

type recordingProvisioner struct {
	got  *IAMProvisionTenantRequest
	resp *IAMProvisionTenantResponse
	err  error
}

func (p *recordingProvisioner) Provision(_ context.Context, req *IAMProvisionTenantRequest) (*IAMProvisionTenantResponse, error) {
	p.got = req
	return p.resp, p.err
}

func TestIAMProvisionTenantRequest_ValidateAcceptsBothModes(t *testing.T) {
	cert := &IAMProvisionTenantRequest{TenantID: "acme", IsolationType: qrdbsdk.TenantIsolationPrefix, AdminCSRPEM: testCSR}
	require.NoError(t, cert.Validate())
	assert.Equal(t, IAMTenantAdminEnrollCert, cert.Enrollment(), "an empty mode defaults to cert")

	invite := &IAMProvisionTenantRequest{TenantID: "acme", IsolationType: qrdbsdk.TenantIsolationPrefix, AdminEnrollment: IAMTenantAdminEnrollInvite, InviteExpiryHours: 48}
	require.NoError(t, invite.Validate())
	assert.Equal(t, IAMTenantAdminEnrollInvite, invite.Enrollment())
}

func TestIAMProvisionTenantRequest_ValidateRefusesBadRequests(t *testing.T) {
	tests := []struct {
		name string
		req  IAMProvisionTenantRequest
		want error
	}{
		{
			name: "missing tenant id would mean the system tenant",
			req:  IAMProvisionTenantRequest{AdminCSRPEM: testCSR},
			want: &ProvisionTenantIDRequiredError{},
		},
		{
			name: "cert mode without a CSR",
			req:  IAMProvisionTenantRequest{TenantID: "acme", AdminEnrollment: IAMTenantAdminEnrollCert},
			want: &ProvisionAdminCSRRequiredError{},
		},
		{
			name: "invite mode with a CSR",
			req:  IAMProvisionTenantRequest{TenantID: "acme", AdminEnrollment: IAMTenantAdminEnrollInvite, AdminCSRPEM: testCSR},
			want: &ProvisionConflictingEnrollmentError{},
		},
		{
			name: "invite mode for the system tenant",
			req:  IAMProvisionTenantRequest{TenantID: qrdbsdk.SystemTenantID, AdminEnrollment: IAMTenantAdminEnrollInvite},
			want: &ProvisionSystemTenantInviteError{},
		},
		{
			name: "unknown mode",
			req:  IAMProvisionTenantRequest{TenantID: "acme", AdminEnrollment: "password"},
			want: &ProvisionEnrollmentModeError{Mode: "password"},
		},
		{
			name: "negative invite lifetime",
			req:  IAMProvisionTenantRequest{TenantID: "acme", AdminEnrollment: IAMTenantAdminEnrollInvite, InviteExpiryHours: -1},
			want: &ProvisionInviteExpiryError{Hours: -1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.req.Validate()
			require.Error(t, err)
			assert.Equal(t, tt.want, err)
			assert.NotEmpty(t, err.Error())
		})
	}
}

func TestIAMServiceWrapper_ProvisionTenant_Delegates(t *testing.T) {
	want := &IAMProvisionTenantResponse{TenantID: "acme", AdminUserID: 42, AdminPending: true, InviteToken: "tok"}
	prov := &recordingProvisioner{resp: want}
	w := &iamServiceWrapper{provider: &mockIAMServiceProvider{provisioner: prov, tenantMgr: newTenantNotFoundManager()}}

	req := &IAMProvisionTenantRequest{TenantID: "acme", IsolationType: qrdbsdk.TenantIsolationPrefix, AdminEnrollment: IAMTenantAdminEnrollInvite}
	got, err := w.ProvisionTenant(context.Background(), req)
	require.NoError(t, err)
	assert.Same(t, want, got)
	assert.Same(t, req, prov.got)
}

func TestIAMServiceWrapper_ProvisionTenant_RefusesBeforeProvisioning(t *testing.T) {
	prov := &recordingProvisioner{}
	w := &iamServiceWrapper{provider: &mockIAMServiceProvider{provisioner: prov}}
	ctx := context.Background()

	_, err := w.ProvisionTenant(ctx, nil)
	assert.True(t, errors.IsInvalidInput(err), "nil request: %v", err)

	_, err = w.ProvisionTenant(ctx, &IAMProvisionTenantRequest{TenantID: "acme"})
	assert.True(t, errors.IsInvalidInput(err), "validation failures are input errors: %v", err)
	var csrErr *ProvisionAdminCSRRequiredError
	assert.True(t, stderrors.As(err, &csrErr), "the typed cause stays in the chain")

	assert.Nil(t, prov.got, "an invalid request never reaches the provisioner")
}

func TestIAMServiceWrapper_ProvisionTenant_ProvisionerMissingOrFailing(t *testing.T) {
	ctx := context.Background()
	req := &IAMProvisionTenantRequest{TenantID: "acme", IsolationType: qrdbsdk.TenantIsolationPrefix, AdminCSRPEM: testCSR}

	w := &iamServiceWrapper{provider: &mockIAMServiceProvider{}}
	_, err := w.ProvisionTenant(ctx, req)
	assert.True(t, errors.Is(err, errors.ErrUnavailable), "no provisioner wired: %v", err)

	lookupErr := stderrors.New("provider down")
	w = &iamServiceWrapper{provider: &mockIAMServiceProvider{provisionerErr: lookupErr}}
	_, err = w.ProvisionTenant(ctx, req)
	assert.ErrorIs(t, err, lookupErr)

	provErr := stderrors.New("provision failed")
	w = &iamServiceWrapper{provider: &mockIAMServiceProvider{provisioner: &recordingProvisioner{err: provErr}, tenantMgr: newTenantNotFoundManager()}}
	_, err = w.ProvisionTenant(ctx, req)
	assert.ErrorIs(t, err, provErr)
}

// newTenantNotFoundManager is a tenant manager that knows no tenant, so the
// tenant being provisioned is new and has no owner.
func newTenantNotFoundManager() *mockTenantManager {
	return &mockTenantManager{getFn: func(_ context.Context, id string) (*iam.Tenant, error) {
		return nil, iam.NewTenantNotFoundError(id)
	}}
}

// newOwnedTenantStore is an identity store in which tenant acme has an
// active owner, alice, holding the tenant administrator role.
func newOwnedTenantStore(t *testing.T) *iam.IdentityStore {
	t.Helper()
	ctx := context.Background()
	mem := iam.NewMemoryStorage()
	store := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: mem, RoleStorage: mem})
	owner, err := store.CreateRole(ctx, "acme", iam.CreateRoleOptions{Name: string(iam.AdminRoleTenantAdmin)})
	require.NoError(t, err)
	_, err = store.CreateUser(ctx, "acme", iam.CreateUserOptions{
		Email: "alice@acme.test", Username: "alice", Roles: []string{owner.ID}, Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)
	has, err := store.HasActiveOwner(ctx, "acme")
	require.NoError(t, err)
	require.True(t, has, "acme has an active owner")
	return store
}

// Provisioning names the tenant's administrator. Once the tenant has an
// active owner, provisioning it again, under another admin username, is
// refused before the provisioner runs, so no user is created.
func TestIAMServiceWrapper_ProvisionTenant_RefusesOwnedTenant(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), tenantctx.SystemTenantID)
	store := newOwnedTenantStore(t)
	prov := &recordingProvisioner{resp: &IAMProvisionTenantResponse{TenantID: "acme"}}
	w := &iamServiceWrapper{provider: &mockIAMServiceProvider{
		provisioner: prov, tenantMgr: &mockTenantManager{}, identityStore: store,
	}}

	req := &IAMProvisionTenantRequest{
		TenantID: "acme", IsolationType: qrdbsdk.TenantIsolationPrefix,
		AdminEnrollment: IAMTenantAdminEnrollInvite, AdminUsername: "mallory",
	}
	_, err := w.ProvisionTenant(ctx, req)
	require.Error(t, err)
	assert.True(t, errors.Is(err, errors.ErrForbidden), "an owned tenant is refused as forbidden: %v", err)
	var cross *tenantctx.CrossTenantError
	require.True(t, stderrors.As(err, &cross), "the refusal is the cross-tenant refusal: %v", err)
	assert.Equal(t, tenantctx.SystemTenantID, cross.CallerTenant)
	assert.Equal(t, "acme", cross.TargetTenant)
	assert.Nil(t, prov.got, "a refused provisioning never reaches the provisioner")

	users, err := store.ListUsers(ctx, "acme", iam.ListOptions{Limit: 100})
	require.NoError(t, err)
	require.Len(t, users, 1, "no user was created")
	assert.Equal(t, "alice", users[0].Username)
}

// A tenant that exists but has no active owner, and a tenant that does not
// exist yet, are still provisioned.
func TestIAMServiceWrapper_ProvisionTenant_OwnerlessTenantIsProvisioned(t *testing.T) {
	ctx := context.Background()
	req := &IAMProvisionTenantRequest{TenantID: "beta", IsolationType: qrdbsdk.TenantIsolationPrefix, AdminEnrollment: IAMTenantAdminEnrollInvite}

	prov := &recordingProvisioner{resp: &IAMProvisionTenantResponse{TenantID: "beta"}}
	w := &iamServiceWrapper{provider: &mockIAMServiceProvider{
		provisioner: prov, tenantMgr: &mockTenantManager{}, identityStore: newOwnedTenantStore(t),
	}}
	_, err := w.ProvisionTenant(ctx, req)
	require.NoError(t, err, "an existing tenant with no owner")
	assert.Same(t, req, prov.got)

	prov = &recordingProvisioner{resp: &IAMProvisionTenantResponse{TenantID: "beta"}}
	w = &iamServiceWrapper{provider: &mockIAMServiceProvider{provisioner: prov, tenantMgr: newTenantNotFoundManager()}}
	_, err = w.ProvisionTenant(ctx, req)
	require.NoError(t, err, "a tenant that does not exist yet")
	assert.Same(t, req, prov.got)
}

// Ownership that cannot be established counts as an owner existing.
func TestIAMServiceWrapper_ProvisionTenant_OwnerUnknownIsRefused(t *testing.T) {
	ctx := context.Background()
	req := &IAMProvisionTenantRequest{TenantID: "acme", IsolationType: qrdbsdk.TenantIsolationPrefix, AdminEnrollment: IAMTenantAdminEnrollInvite}
	cases := map[string]*mockIAMServiceProvider{
		"no tenant manager":          {},
		"tenant manager fails":       {tenantMgrErr: stderrors.New("down")},
		"tenant lookup fails":        {tenantMgr: &mockTenantManager{getFn: func(context.Context, string) (*iam.Tenant, error) { return nil, stderrors.New("down") }}},
		"existing tenant, no store":  {tenantMgr: &mockTenantManager{}},
		"existing tenant, store err": {tenantMgr: &mockTenantManager{}, identityStoreErr: stderrors.New("down")},
	}
	for name, provider := range cases {
		t.Run(name, func(t *testing.T) {
			prov := &recordingProvisioner{}
			provider.provisioner = prov
			_, err := (&iamServiceWrapper{provider: provider}).ProvisionTenant(ctx, req)
			assert.True(t, errors.Is(err, errors.ErrForbidden), "refused: %v", err)
			assert.Nil(t, prov.got, "never reaches the provisioner")
		})
	}
}

func TestIAMServiceAdapter_GetTenantProvisioner(t *testing.T) {
	ctx := context.Background()

	got, err := (&iamServiceAdapter{}).GetTenantProvisioner(ctx)
	require.NoError(t, err)
	assert.Nil(t, got, "no components means no provisioner")

	prov := &recordingProvisioner{}
	got, err = (&iamServiceAdapter{components: &mockIAMComponents{provisioner: prov}}).GetTenantProvisioner(ctx)
	require.NoError(t, err)
	assert.Same(t, prov, got)
}
