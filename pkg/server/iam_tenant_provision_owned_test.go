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
