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

package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

// plainIAMService has the IAMService methods and no other capability.
type plainIAMService struct{ IAMService }

// recordingTenantManager records the options of each update.
type recordingTenantManager struct {
	iam.TenantManager
	updates []iam.UpdateTenantOptions
}

func (m *recordingTenantManager) UpdateTenant(ctx context.Context, id string, opts iam.UpdateTenantOptions) (*iam.Tenant, error) {
	m.updates = append(m.updates, opts)
	return m.TenantManager.UpdateTenant(ctx, id, opts)
}

// TestIAMServer_UpdateTenantKeepsTheFieldsItDoesNotName proves an update keeps
// the unnamed fields with the server's own service, which changes single
// settings, and with a service that has the IAMService methods alone.
func TestIAMServer_UpdateTenantKeepsTheFieldsItDoesNotName(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	ctx := callerContext("acme")
	for name, tc := range map[string]struct {
		service func(*IAMServiceAdapter) IAMService
		patches bool
	}{
		"own service":   {func(a *IAMServiceAdapter) IAMService { return a }, true},
		"plain service": {func(a *IAMServiceAdapter) IAMService { return plainIAMService{a} }, false},
	} {
		t.Run(name, func(t *testing.T) {
			tenants := &recordingTenantManager{TenantManager: iam.NewDefaultTenantManager(iam.NewMemoryStorage())}
			_, err := tenants.CreateTenant(ctx, iam.CreateTenantOptions{ID: "acme", Name: "Acme", Settings: &iam.TenantSettings{
				MaxUsers:      42,
				SandboxPolicy: "required",
				MFAPolicy:     &iam.MFAPolicy{Required: true, GracePeriodDays: 3},
				NamedNetworks: map[string][]string{"office": {"10.0.0.0/8"}},
			}})
			require.NoError(t, err)
			srv := NewIAMServer(tc.service(NewIAMServiceAdapter(tenants, nil, nil, nil, nil, nil)), log)

			updated, err := srv.UpdateTenant(ctx, &iampb.UpdateTenantRequest{Id: "acme", Settings: &iampb.TenantSettings{
				MaxUsers: proto.Int32(0), DisplayName: proto.String("Acme Corp"),
			}})
			require.NoError(t, err)
			assert.Equal(t, "Acme", updated.Name)
			assert.Zero(t, updated.Settings.GetMaxUsers())
			assert.True(t, updated.Settings.GetMfaRequired())
			updated, err = srv.UpdateTenant(ctx, &iampb.UpdateTenantRequest{Id: "acme", Name: "New", Settings: &iampb.TenantSettings{
				MfaRequired: proto.Bool(false), NamedNetworks: map[string]string{"vpn": "172.16.0.0/12"},
			}})
			require.NoError(t, err)
			assert.False(t, updated.Settings.GetMfaRequired())

			stored, err := tenants.GetTenant(ctx, "acme")
			require.NoError(t, err)
			assert.Equal(t, "New", stored.Name)
			assert.Equal(t, iam.TenantSettings{
				DisplayName:   "Acme Corp",
				SandboxPolicy: "required",
				MFAPolicy:     &iam.MFAPolicy{GracePeriodDays: 3},
				NamedNetworks: map[string][]string{"vpn": {"172.16.0.0/12"}},
			}, stored.Settings)
			require.Len(t, tenants.updates, 2)
			for _, opts := range tenants.updates {
				assert.Equal(t, tc.patches, opts.Settings == nil, "a patch does not replace the settings whole")
			}
		})
	}
}

// TestIAMServer_ReportsTheMFARequirementOfEitherSetting proves a tenant whose
// MFA requirement was stored as mfa_required alone, as REST and MCP store it,
// reads the same over gRPC, and that one created over gRPC stores both.
func TestIAMServer_ReportsTheMFARequirementOfEitherSetting(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	tenants := iam.NewDefaultTenantManager(iam.NewMemoryStorage())
	srv := NewIAMServer(NewIAMServiceAdapter(tenants, nil, nil, nil, nil, nil), log)

	ctx := callerContext("acme")
	_, err = tenants.CreateTenant(ctx, iam.CreateTenantOptions{
		ID: "acme", Name: "Acme", Settings: &iam.TenantSettings{MFARequired: true},
	})
	require.NoError(t, err)
	got, err := srv.GetTenant(ctx, &iampb.GetTenantRequest{Id: "acme"})
	require.NoError(t, err)
	assert.True(t, got.Settings.GetMfaRequired())

	ctx = callerContext("globex")
	_, err = srv.CreateTenant(ctx, &iampb.CreateTenantRequest{
		Id: "globex", Name: "Globex", Settings: &iampb.TenantSettings{MfaRequired: proto.Bool(true)},
	})
	require.NoError(t, err)
	stored, err := tenants.GetTenant(ctx, "globex")
	require.NoError(t, err)
	assert.True(t, stored.Settings.MFARequired)
	assert.True(t, stored.Settings.RequiresMFA())
}
