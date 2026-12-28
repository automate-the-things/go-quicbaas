//go:build mcp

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

package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// TestExecuteIAMTenantUpdate_KeepsTheSettingsItDoesNotName proves an update of
// some settings keeps the others, and that a present 0 or false is applied.
func TestExecuteIAMTenantUpdate_KeepsTheSettingsItDoesNotName(t *testing.T) {
	cases := []struct {
		name     string
		settings map[string]interface{}
		want     iam.TenantSettings
	}{
		{
			name:     "another setting",
			settings: map[string]interface{}{"authz_mode": "rbac"},
			want:     iam.TenantSettings{MaxUsers: 42, MFARequired: true, AuthzMode: "rbac"},
		},
		{
			name:     "zero max_users sent as a string",
			settings: map[string]interface{}{"max_users": "0"},
			want:     iam.TenantSettings{MFARequired: true},
		},
		{
			name:     "a display name of digits",
			settings: map[string]interface{}{"display_name": "360"},
			want:     iam.TenantSettings{MaxUsers: 42, MFARequired: true, DisplayName: "360"},
		},
		{
			name:     "false mfa_required",
			settings: map[string]interface{}{"mfa_required": false},
			want:     iam.TenantSettings{MaxUsers: 42, MFAPolicy: &iam.MFAPolicy{}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := newTenantBackedIAMService(t)
			reg := newIAMTestRegistry(svc)
			ctx := tenantctx.WithTenant(context.Background(), "acme")

			_, err := reg.executeIAMTool(ctx, "quicbaas_iam_tenant_update",
				map[string]interface{}{"id": "acme", "settings": tc.settings})
			require.NoError(t, err)

			got, err := svc.GetTenant(ctx, &service.GetTenantRequest{ID: "acme"})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Tenant.Settings)
		})
	}
}

// TestExecuteIAMTenantUpdate_NullClearsASetting proves an explicit null clears
// an override and that an update that does not name it keeps it.
func TestExecuteIAMTenantUpdate_NullClearsASetting(t *testing.T) {
	svc, _ := newTenantBackedIAMService(t)
	reg := newIAMTestRegistry(svc)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	update := func(settings map[string]interface{}) iam.TenantSettings {
		_, err := reg.executeIAMTool(ctx, "quicbaas_iam_tenant_update",
			map[string]interface{}{"id": "acme", "settings": settings})
		require.NoError(t, err)
		got, err := svc.GetTenant(ctx, &service.GetTenantRequest{ID: "acme"})
		require.NoError(t, err)
		return got.Tenant.Settings
	}

	set := update(map[string]interface{}{"webauthn": map[string]interface{}{"rp_id": "acme.example.com"}})
	require.NotNil(t, set.WebAuthn)
	kept := update(map[string]interface{}{"max_users": 7})
	assert.Equal(t, set.WebAuthn, kept.WebAuthn)
	cleared := update(map[string]interface{}{"webauthn": nil})
	assert.Nil(t, cleared.WebAuthn)
	assert.Equal(t, 7, cleared.MaxUsers)
}

// TestExecuteIAMTenant_RefusesArgumentsThatDoNotDecode proves a tenant create
// or update with an argument of another type is invalid input and stores
// nothing.
func TestExecuteIAMTenant_RefusesArgumentsThatDoNotDecode(t *testing.T) {
	cases := []struct {
		name  string
		field string
		value interface{}
	}{
		{"settings value of another type", "settings", map[string]interface{}{"max_users": "many"}},
		{"settings that are not an object", "settings", "max_users=5"},
		{"settings with an unknown key", "settings", map[string]interface{}{"max_users": 5, "max_user": 5}},
		{"settings with an unknown nested key", "settings", map[string]interface{}{"webauthn": map[string]interface{}{"rpid": "acme.example.com"}}},
		{"quotas with an unknown key", "quotas", map[string]interface{}{"max_apps": 5, "max_users": 5}},
		{"quotas value of another type", "quotas", map[string]interface{}{"max_apps": []interface{}{}}},
		{"quotas that are not an object", "quotas", float64(5)},
		{"name that is not a string", "name", float64(5)},
		{"display_name that is not a string", "display_name", true},
	}
	for _, tc := range cases {
		t.Run("update/"+tc.name, func(t *testing.T) {
			svc, updates := newTenantBackedIAMService(t)
			reg := newIAMTestRegistry(svc)
			ctx := tenantctx.WithTenant(context.Background(), "acme")

			_, err := reg.executeIAMTool(ctx, "quicbaas_iam_tenant_update",
				map[string]interface{}{"id": "acme", tc.field: tc.value})

			require.Error(t, err)
			assert.Equal(t, mcptransport.MCPInvalidInput, toolErrorCode(err))
			assert.Contains(t, err.Error(), tc.field)
			assert.Zero(t, *updates)
		})
		if tc.field == "display_name" {
			continue // the create tool has no display_name
		}
		t.Run("create/"+tc.name, func(t *testing.T) {
			created := false
			reg := newIAMTestRegistry(&mockIAMService{
				createTenantFunc: func(context.Context, *service.CreateTenantRequest) (*service.CreateTenantResponse, error) {
					created = true
					return &service.CreateTenantResponse{Tenant: &iam.Tenant{ID: "acme"}}, nil
				},
			})
			args := map[string]interface{}{"name": "Acme"}
			args[tc.field] = tc.value

			_, err := reg.executeIAMTenantCreate(context.Background(), args)

			require.Error(t, err)
			assert.Equal(t, mcptransport.MCPInvalidInput, toolErrorCode(err))
			assert.Contains(t, err.Error(), tc.field)
			assert.False(t, created)
		})
	}
}
