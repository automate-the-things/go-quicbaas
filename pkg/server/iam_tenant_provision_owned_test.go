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
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// Provisioning a tenant that already has an active owner is refused by the
// provisioner itself, so the production gRPC adapter, which calls it
// directly, refuses it too: in either enrollment mode, with another
// administrator name, and before the tenant record or its users change.
func TestTenantProvisioner_OwnedTenantIsRefusedThroughTheGRPCAdapter(t *testing.T) {
	tests := map[string]func(t *testing.T) *service.IAMProvisionTenantRequest{
		"certificate mode": func(t *testing.T) *service.IAMProvisionTenantRequest {
			return &service.IAMProvisionTenantRequest{
				IsolationType: qrdbsdk.TenantIsolationPrefix,
				TenantID:      provisionTenantID,
				Name:          "Renamed",
				AdminUsername: "intruder",
				AdminCSRPEM:   string(makeCSRPEM(t, "intruder")),
			}
		},
		"invite mode": func(*testing.T) *service.IAMProvisionTenantRequest {
			req := inviteRequest()
			req.Name = "Renamed"
			req.AdminUsername = "intruder"
			return req
		},
	}
	for name, request := range tests {
		t.Run(name, func(t *testing.T) {
			f := newProvisionFixture(t)
			ctx := context.Background()
			first, _ := provisionCertTenant(t, f, provisionTenantID)
			before, err := f.c.tenantManager.GetTenant(ctx, provisionTenantID)
			require.NoError(t, err)

			adapter := grpcapi.NewIAMServiceAdapter(nil, nil, nil, nil, nil, nil)
			adapter.SetTenantProvisioner(f.p)
			resp, err := adapter.ProvisionTenant(ctx, request(t))
			assert.Nil(t, resp, "a refused provision returns no admin, certificate or invite")
			var qe *dberrors.QBError
			require.True(t, errors.As(err, &qe), "want a *QBError, got %v", err)
			assert.Equal(t, dberrors.ErrForbidden, qe.Code)
			var cross *tenantctx.CrossTenantError
			require.ErrorAs(t, err, &cross)
			assert.Equal(t, provisionTenantID, cross.TargetTenant)

			after, err := f.c.tenantManager.GetTenant(ctx, provisionTenantID)
			require.NoError(t, err)
			assert.Equal(t, before.Name, after.Name, "the tenant record is not changed")
			_, err = f.c.identityStore.GetUserByUsername(ctx, provisionTenantID, "intruder")
			require.Error(t, err, "no administrator is created")
			owned, err := f.c.identityStore.HasActiveOwner(ctx, provisionTenantID)
			require.NoError(t, err)
			assert.True(t, owned)
			admin, err := f.c.identityStore.GetUser(ctx, provisionTenantID, first.AdminUserID)
			require.NoError(t, err)
			assert.Equal(t, iam.LifecycleActive, admin.Lifecycle, "the owner is untouched")
		})
	}
}

// An owner that activates between the ownership check and the tenant write
// must not see the system issue a second administrator certificate: the
// cert-mode recheck refuses the call and deletes the admin it created.
func TestTenantProvisioner_CertModeRefusesWhenAnOwnerActivatesMidProvision(t *testing.T) {
	f := newProvisionFixture(t)
	ctx := context.Background()

	pending, err := f.p.Provision(ctx, inviteRequest())
	require.NoError(t, err)
	require.True(t, pending.AdminPending, "the seeded owner starts pending")

	activated := false
	f.p.afterOwnerCheck = func() {
		if activated {
			return
		}
		activated = true
		owner, err := f.c.identityStore.GetUser(ctx, provisionTenantID, pending.AdminUserID)
		require.NoError(t, err)
		owner.Lifecycle = iam.LifecycleActive
		require.NoError(t, f.storage.UpdateUser(ctx, owner))
	}

	resp, err := f.p.Provision(ctx, &service.IAMProvisionTenantRequest{
		IsolationType: qrdbsdk.TenantIsolationPrefix,
		TenantID:      provisionTenantID,
		AdminUsername: "second",
		AdminCSRPEM:   string(makeCSRPEM(t, "second")),
	})
	require.True(t, activated, "the hook ran between the check and the write")
	assert.Nil(t, resp, "a refused provision returns no admin or certificate")
	var qe *dberrors.QBError
	require.True(t, errors.As(err, &qe), "want a *QBError, got %v", err)
	assert.Equal(t, dberrors.ErrForbidden, qe.Code)
	var cross *tenantctx.CrossTenantError
	require.ErrorAs(t, err, &cross)
	assert.Equal(t, provisionTenantID, cross.TargetTenant)

	_, err = f.c.identityStore.GetUserByUsername(ctx, provisionTenantID, "second")
	require.Error(t, err, "the admin this call created is deleted")
	owner, err := f.c.identityStore.GetUser(ctx, provisionTenantID, pending.AdminUserID)
	require.NoError(t, err)
	assert.Equal(t, iam.LifecycleActive, owner.Lifecycle, "the activated owner is untouched")
}

// endInviteClaim ends the first-owner claim the invite of the pending admin
// adminUserID holds, as the end of its lease does.
func endInviteClaim(t *testing.T, f *provisionFixture, adminUserID uint64) {
	t.Helper()
	ctx := context.Background()
	claimer, ok := f.c.tenantManager.(iam.TenantOwnerClaimer)
	require.True(t, ok, "the fixture's tenant manager takes first-owner claims")
	claim, err := claimer.ResumeTenantOwnerClaim(ctx, provisionTenantID, iam.TenantOwnerInviteHolder(adminUserID))
	require.NoError(t, err)
	require.NoError(t, claim.Release(ctx))
}

// ownerActivatingFactors activates the tenant's pending owner while the
// certificate of another administrator is enrolled.
type ownerActivatingFactors struct {
	qrdbsdk.UserAuthFactorServicer
	activate func()
}

func (s *ownerActivatingFactors) Add(ctx context.Context, userID uint64, factor *qrdbsdk.AuthFactor) error {
	if err := s.UserAuthFactorServicer.Add(ctx, userID, factor); err != nil {
		return err
	}
	s.activate()
	return nil
}

// An owner that activates while the new administrator's certificate is being
// enrolled is seen as well: the call is refused, and the administrator it
// created is deleted with the login factor.
func TestTenantProvisioner_CertModeRefusesWhenAnOwnerActivatesDuringEnrollment(t *testing.T) {
	f := newProvisionFixture(t)
	ctx := context.Background()

	pending, err := f.p.Provision(ctx, inviteRequest())
	require.NoError(t, err)
	require.True(t, pending.AdminPending, "the seeded owner starts pending")
	// The owner below activates by a direct write, past the first-owner
	// claim its invite holds; the claim is ended, as its lease ending does,
	// so this provisioning reaches the enrollment and its post-enrollment
	// check is what refuses it.
	endInviteClaim(t, f, pending.AdminUserID)

	var enrolled []uint64
	f.p.certLoginFactors, err = iam.NewCertLoginFactorEnroller(&ownerActivatingFactors{
		UserAuthFactorServicer: f.factors,
		activate: func() {
			second, err := f.c.identityStore.GetUserByUsername(ctx, provisionTenantID, "second")
			require.NoError(t, err)
			enrolled = append(enrolled, second.ID)
			owner, err := f.c.identityStore.GetUser(ctx, provisionTenantID, pending.AdminUserID)
			require.NoError(t, err)
			owner.Lifecycle = iam.LifecycleActive
			require.NoError(t, f.storage.UpdateUser(ctx, owner))
		},
	})
	require.NoError(t, err)

	resp, err := f.p.Provision(ctx, &service.IAMProvisionTenantRequest{
		IsolationType: qrdbsdk.TenantIsolationPrefix,
		TenantID:      provisionTenantID,
		AdminUsername: "second",
		AdminCSRPEM:   string(makeCSRPEM(t, "second")),
	})
	require.Len(t, enrolled, 1, "the owner activated during the enrollment")
	assert.Nil(t, resp, "a refused provision returns no admin or certificate")
	var qe *dberrors.QBError
	require.ErrorAs(t, err, &qe)
	assert.Equal(t, dberrors.ErrForbidden, qe.Code)
	var cross *tenantctx.CrossTenantError
	require.ErrorAs(t, err, &cross)
	assert.Equal(t, provisionTenantID, cross.TargetTenant)

	_, err = f.c.identityStore.GetUser(ctx, provisionTenantID, enrolled[0])
	require.Error(t, err, "the admin this call created is deleted")
	left, err := f.factors.List(ctx, enrolled[0])
	require.NoError(t, err)
	require.Len(t, left, 1, "the certificate was enrolled before the refusal")
	assert.False(t, left[0].IsActive(), "the deleted admin's login factor is revoked")
	owner, err := f.c.identityStore.GetUser(ctx, provisionTenantID, pending.AdminUserID)
	require.NoError(t, err)
	assert.Equal(t, iam.LifecycleActive, owner.Lifecycle, "the activated owner is untouched")
}

// irrevocableFactors fails every factor removal.
// unlistableUserStorage fails every user listing while err is set.
type unlistableUserStorage struct {
	iam.UserStorage
	err error
}

func (s *unlistableUserStorage) ListUsers(ctx context.Context, tenantID string, opts iam.ListOptions) ([]*iam.User, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.UserStorage.ListUsers(ctx, tenantID, opts)
}

// An ownership recheck that cannot be answered hands out no certificate and
// deletes the administrator, but it is reported as the failed lookup it is,
// never as the refusal of an owned tenant: a retry may succeed.
func TestTenantProvisioner_CertModeRecheckFailureIsNotAnOwner(t *testing.T) {
	cause := errors.New("user directory unavailable")
	provision := func(t *testing.T, f *provisionFixture, users *unlistableUserStorage) (*service.IAMProvisionTenantResponse, uint64, error) {
		t.Helper()
		ctx := context.Background()
		var created uint64
		enroller, err := iam.NewCertLoginFactorEnroller(&ownerActivatingFactors{
			UserAuthFactorServicer: f.factors,
			activate: func() {
				admin, err := f.c.identityStore.GetUserByUsername(ctx, provisionTenantID, "admin")
				require.NoError(t, err)
				created = admin.ID
				users.err = cause
			},
		})
		require.NoError(t, err)
		f.p.certLoginFactors = enroller
		resp, err := f.p.Provision(ctx, &service.IAMProvisionTenantRequest{
			IsolationType: qrdbsdk.TenantIsolationPrefix,
			TenantID:      provisionTenantID,
			AdminCSRPEM:   string(makeCSRPEM(t, "admin")),
		})
		require.NotZero(t, created, "the lookup fails only after the enrollment")
		return resp, created, err
	}

	t.Run("the administrator is rolled back", func(t *testing.T) {
		storage := iam.NewMemoryStorage()
		users := &unlistableUserStorage{UserStorage: storage}
		f := newProvisionFixtureOver(t, storage, users)
		enroller := f.p.certLoginFactors

		resp, created, err := provision(t, f, users)
		assert.Nil(t, resp, "no certificate is handed out")
		require.ErrorIs(t, err, cause)
		var provisionErr *TenantProvisionError
		require.ErrorAs(t, err, &provisionErr)
		var cross *tenantctx.CrossTenantError
		assert.False(t, errors.As(err, &cross), "a failed lookup is not an owner: %v", err)

		_, err = f.c.identityStore.GetUser(context.Background(), provisionTenantID, created)
		require.Error(t, err, "the admin this call created is deleted")
		left, err := f.factors.List(context.Background(), created)
		require.NoError(t, err)
		require.Len(t, left, 1)
		assert.False(t, left[0].IsActive(), "its login factor is revoked")

		users.err = nil
		f.p.certLoginFactors = enroller
		retried, _ := provisionCertTenant(t, f, provisionTenantID)
		assert.NotEmpty(t, retried.AdminCertPEM, "a retry provisions the tenant")
	})

	t.Run("a failed rollback is reported with the lookup failure", func(t *testing.T) {
		storage := iam.NewMemoryStorage()
		users := &unlistableUserStorage{UserStorage: undeletableUserStorage{storage}}
		f := newProvisionFixtureOver(t, storage, users)

		resp, created, err := provision(t, f, users)
		assert.Nil(t, resp)
		var rollbackErr *TenantProvisionRollbackError
		require.ErrorAs(t, err, &rollbackErr)
		assert.Equal(t, created, rollbackErr.AdminUserID)
		require.ErrorIs(t, err, cause)
		require.ErrorIs(t, err, errUserDelete)
		assert.True(t, iam.IsReplayUnsafe(err), "the administrator is left behind")
	})
}

type irrevocableFactors struct {
	qrdbsdk.UserAuthFactorServicer
	err error
}

func (s *irrevocableFactors) Remove(context.Context, string, bool) error { return s.err }

// A login factor that cannot be revoked is reported, and the administrator is
// deleted all the same.
func TestTenantProvisioner_RollbackReportsAFactorItCannotRevoke(t *testing.T) {
	f := newProvisionFixture(t)
	ctx := context.Background()
	resp, _ := provisionCertTenant(t, f, provisionTenantID)
	cause := errors.New("factor store unavailable")
	f.p.factors = func() qrdbsdk.UserAuthFactorServicer {
		return &irrevocableFactors{UserAuthFactorServicer: f.factors, err: cause}
	}

	err := f.p.rollback(ctx, provisionTenantID, resp.AdminUserID)
	require.ErrorIs(t, err, cause)
	var removeErr *iam.CertLoginFactorRemoveError
	require.ErrorAs(t, err, &removeErr)
	assert.NotEmpty(t, removeErr.FactorID)
	_, err = f.c.identityStore.GetUser(ctx, provisionTenantID, resp.AdminUserID)
	require.Error(t, err, "the admin is deleted")
}

// An active owner who holds the administrator role only through a role
// binding owns the tenant: provisioning it again is refused in either mode.
func TestTenantProvisioner_BindingOnlyOwnerIsRefused(t *testing.T) {
	for name, request := range map[string]func(t *testing.T) *service.IAMProvisionTenantRequest{
		"certificate mode": func(t *testing.T) *service.IAMProvisionTenantRequest {
			return &service.IAMProvisionTenantRequest{
				IsolationType: qrdbsdk.TenantIsolationPrefix,
				TenantID:      provisionTenantID,
				AdminUsername: "intruder",
				AdminCSRPEM:   string(makeCSRPEM(t, "intruder")),
			}
		},
		"invite mode": func(*testing.T) *service.IAMProvisionTenantRequest {
			req := inviteRequest()
			req.AdminUsername = "intruder"
			return req
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newProvisionFixture(t)
			ctx := context.Background()
			pending, err := f.p.Provision(ctx, inviteRequest())
			require.NoError(t, err)
			owner, err := f.c.identityStore.CreateUser(ctx, provisionTenantID, iam.CreateUserOptions{
				Email: "bound@acme.test", Username: "bound", Lifecycle: iam.LifecycleActive,
			})
			require.NoError(t, err)
			bound, err := f.c.identityStore.UpdateUser(ctx, provisionTenantID, owner.ID, iam.UpdateUserOptions{
				RoleBindings: &[]qrdbsdk.RoleBinding{{RoleID: pending.AdminRoleID, TenantID: provisionTenantID}},
			})
			require.NoError(t, err)
			require.NotContains(t, bound.Roles, pending.AdminRoleID, "the owner holds the role by its binding only")

			resp, err := f.p.Provision(ctx, request(t))
			assert.Nil(t, resp)
			var qe *dberrors.QBError
			require.ErrorAs(t, err, &qe)
			assert.Equal(t, dberrors.ErrForbidden, qe.Code)
			_, err = f.c.identityStore.GetUserByUsername(ctx, provisionTenantID, "intruder")
			require.Error(t, err, "no administrator is created")
		})
	}
}

// A tenant whose ownership cannot be established is treated as owned: the
// provisioner refuses before any write.
func TestTenantProvisioner_UnknownOwnershipIsRefused(t *testing.T) {
	f := newProvisionFixture(t)
	f.p.tenants = &ownershipUnknownTenants{TenantManager: f.c.tenantManager}
	resp, err := f.p.Provision(context.Background(), inviteRequest())
	assert.Nil(t, resp)
	var qe *dberrors.QBError
	require.True(t, errors.As(err, &qe), "want a *QBError, got %v", err)
	assert.Equal(t, dberrors.ErrForbidden, qe.Code)
	f.requireNoTenant(t)
}

// ownershipUnknownTenants is a tenant manager whose lookup fails with an
// error that is not a not-found.
type ownershipUnknownTenants struct {
	iam.TenantManager
}

func (ownershipUnknownTenants) GetTenant(context.Context, string) (*iam.Tenant, error) {
	return nil, errors.New("tenant directory unavailable")
}
