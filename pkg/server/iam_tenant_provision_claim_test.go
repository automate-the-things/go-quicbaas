//go:build !integration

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
	"strconv"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func ownerClaimer(t *testing.T, f *provisionFixture) iam.TenantOwnerClaimer {
	t.Helper()
	claimer, ok := f.c.tenantManager.(iam.TenantOwnerClaimer)
	require.True(t, ok, "the fixture's tenant manager takes first-owner claims")
	return claimer
}

func requireOwnedTenantRefusal(t *testing.T, err error) {
	t.Helper()
	var qe *dberrors.QBError
	require.True(t, errors.As(err, &qe), "want a *QBError, got %v", err)
	assert.Equal(t, dberrors.ErrForbidden, qe.Code)
	var cross *tenantctx.CrossTenantError
	require.ErrorAs(t, err, &cross)
	assert.Equal(t, provisionTenantID, cross.TargetTenant)
}

// Two certificate provisionings of a new tenant at the same time, each with
// its own administrator name, give the tenant one owner: one is provisioned,
// the others are refused and leave no administrator behind.
func TestTenantProvisioner_ConcurrentCertProvisionsGiveOneOwner(t *testing.T) {
	f := newProvisionFixture(t)
	ctx := context.Background()
	const callers = 2
	names := make([]string, callers)
	csrs := make([]string, callers)
	for i := range callers {
		names[i] = "admin" + strconv.Itoa(i)
		csrs[i] = string(makeCSRPEM(t, names[i]))
	}

	resps := make([]*service.IAMProvisionTenantResponse, callers)
	errs := make([]error, callers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			resps[i], errs[i] = f.p.Provision(ctx, &service.IAMProvisionTenantRequest{
				IsolationType: qrdbsdk.TenantIsolationPrefix,
				TenantID:      provisionTenantID,
				AdminUsername: names[i],
				AdminCSRPEM:   csrs[i],
			})
		}()
	}
	close(start)
	wg.Wait()

	provisioned := 0
	for i := range callers {
		if errs[i] == nil {
			provisioned++
			assert.NotEmpty(t, resps[i].AdminCertPEM)
			continue
		}
		assert.Nil(t, resps[i], "a refused provision returns no admin or certificate")
		requireOwnedTenantRefusal(t, errs[i])
		_, err := f.c.identityStore.GetUserByUsername(ctx, provisionTenantID, names[i])
		require.Error(t, err, "a refused provision leaves no administrator")
	}
	assert.Equal(t, 1, provisioned, "exactly one provisioning gives the tenant its owner")
	owned, err := f.c.identityStore.HasActiveOwner(ctx, provisionTenantID)
	require.NoError(t, err)
	assert.True(t, owned)
}

// A provisioning while another first-owner transition holds the tenant's
// claim is refused before anything is written.
func TestTenantProvisioner_HeldClaimRefusesProvision(t *testing.T) {
	f := newProvisionFixture(t)
	ctx := context.Background()
	held, err := ownerClaimer(t, f).ClaimTenantOwner(ctx, provisionTenantID, "provision:other", time.Minute)
	require.NoError(t, err)

	resp, err := f.p.Provision(ctx, &service.IAMProvisionTenantRequest{
		IsolationType: qrdbsdk.TenantIsolationPrefix,
		TenantID:      provisionTenantID,
		AdminCSRPEM:   string(makeCSRPEM(t, "admin")),
	})
	assert.Nil(t, resp)
	requireOwnedTenantRefusal(t, err)
	require.ErrorIs(t, err, iam.ErrTenantOwnerClaimed)
	f.requireNoTenant(t)

	require.NoError(t, held.Release(ctx))
	retried, _ := provisionCertTenant(t, f, provisionTenantID)
	assert.NotEmpty(t, retried.AdminCertPEM, "a released claim lets the provision through")
}

// A provisioning that fails gives the tenant's claim back, and one that
// leaves a pending invitee hands the claim to it.
func TestTenantProvisioner_ClaimIsGivenBackOrHandedToTheInvitee(t *testing.T) {
	t.Run("failed provision", func(t *testing.T) {
		f := newProvisionFixture(t)
		ctx := context.Background()
		f.p.invites = &failingInviteStore{InviteStore: f.c.inviteStore, fail: true}

		_, err := f.p.Provision(ctx, inviteRequest())
		require.ErrorIs(t, err, errInviteMint, "the provision fails after it took the claim")

		claim, err := ownerClaimer(t, f).ClaimTenantOwner(ctx, provisionTenantID, "provision:next", time.Minute)
		require.NoError(t, err, "the failed provision left the tenant free")
		require.NoError(t, claim.Release(ctx))
	})

	t.Run("pending invitee", func(t *testing.T) {
		f := newProvisionFixture(t)
		ctx := context.Background()
		pending, err := f.p.Provision(ctx, inviteRequest())
		require.NoError(t, err)
		require.True(t, pending.AdminPending)

		_, err = ownerClaimer(t, f).ClaimTenantOwner(ctx, provisionTenantID, "provision:next", time.Minute)
		require.ErrorIs(t, err, iam.ErrTenantOwnerClaimed, "the invitee holds the claim")
		endInviteClaim(t, f, pending.AdminUserID)
	})
}
