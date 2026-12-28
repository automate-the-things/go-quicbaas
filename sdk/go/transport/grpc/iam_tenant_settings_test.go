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
	grpclib "google.golang.org/grpc"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	serveriam "github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// iamServerClient hands each request to the real gRPC IAM server, as a caller
// of the tenant "acme".
type iamServerClient struct {
	iampb.IAMServiceClient
	server      *grpcapi.IAMServer
	tenantCalls int
}

func (c *iamServerClient) CreateTenant(ctx context.Context, in *iampb.CreateTenantRequest, _ ...grpclib.CallOption) (*iampb.Tenant, error) {
	c.tenantCalls++
	return c.server.CreateTenant(tenantctx.WithTenant(ctx, "acme"), in)
}

func (c *iamServerClient) UpdateTenant(ctx context.Context, in *iampb.UpdateTenantRequest, _ ...grpclib.CallOption) (*iampb.Tenant, error) {
	c.tenantCalls++
	return c.server.UpdateTenant(tenantctx.WithTenant(ctx, "acme"), in)
}

func (c *iamServerClient) GetTenant(ctx context.Context, in *iampb.GetTenantRequest, _ ...grpclib.CallOption) (*iampb.Tenant, error) {
	return c.server.GetTenant(tenantctx.WithTenant(ctx, "acme"), in)
}

func newIAMServerClient(t *testing.T) (*iamServerClient, *serveriam.DefaultTenantManager) {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	mem := serveriam.NewMemoryStorage()
	tenants := serveriam.NewDefaultTenantManager(mem)
	tenants.SetUserStorage(mem)
	store := serveriam.NewIdentityStore(serveriam.IdentityStoreOptions{UserStorage: mem, RoleStorage: mem, Tenants: tenants})
	adapter := grpcapi.NewIAMServiceAdapter(tenants, store, nil, nil, nil, nil)
	return &iamServerClient{server: grpcapi.NewIAMServer(adapter, log)}, tenants
}

func updateTenantCall(req *iam.UpdateTenantRequest) map[string]interface{} {
	return map[string]interface{}{"tenant_id": "acme", "request": req}
}

// TestIAMHandler_TenantSettingsReachTheirFields proves a create and an update
// store the user limit, the MFA requirement and the display name as such and
// add no named network, and that an update applies a present 0 and false and
// keeps what it does not name.
func TestIAMHandler_TenantSettingsReachTheirFields(t *testing.T) {
	ctx := context.Background()
	client, tenants := newIAMServerClient(t)
	h := &iamHandler{}
	stored := func() serveriam.TenantSettings {
		tenant, err := tenants.GetTenant(tenantctx.WithTenant(ctx, "acme"), "acme")
		require.NoError(t, err)
		require.NotNil(t, tenant.Settings.MFAPolicy)
		assert.Empty(t, tenant.Settings.NamedNetworks)
		return tenant.Settings
	}

	_, err := h.handleCreateTenant(ctx, client, &iam.CreateTenantRequest{
		ID: "acme", Name: "acme", DisplayName: "Acme Corp",
		Settings: map[string]string{"max_users": "7", "mfa_required": "true"},
	})
	require.NoError(t, err)
	got := stored()
	assert.Equal(t, 7, got.MaxUsers)
	assert.True(t, got.MFAPolicy.Required)
	assert.Equal(t, "Acme Corp", got.DisplayName)

	_, err = h.handleUpdateTenant(ctx, client, updateTenantCall(&iam.UpdateTenantRequest{
		Settings: map[string]string{"max_users": "0"},
	}))
	require.NoError(t, err)
	got = stored()
	assert.Zero(t, got.MaxUsers)
	assert.True(t, got.MFAPolicy.Required)
	assert.Equal(t, "Acme Corp", got.DisplayName)

	_, err = h.handleUpdateTenant(ctx, client, updateTenantCall(&iam.UpdateTenantRequest{
		DisplayName: "New", Settings: map[string]string{"max_users": "9", "mfa_required": "false"},
	}))
	require.NoError(t, err)
	got = stored()
	assert.Equal(t, 9, got.MaxUsers)
	assert.False(t, got.MFAPolicy.Required)
	assert.Equal(t, "New", got.DisplayName)
}

// TestIAMHandler_TenantSettingsRoundTrip proves the responses of a create,
// update and get carry max_users, mfa_required and the named networks, and
// that an update keeps the networks it does not name.
func TestIAMHandler_TenantSettingsRoundTrip(t *testing.T) {
	ctx := context.Background()
	client, tenants := newIAMServerClient(t)
	h := &iamHandler{}
	sent := map[string]string{"max_users": "7", "mfa_required": "true", "office": "10.0.0.0/8"}

	created, err := h.handleCreateTenant(ctx, client, &iam.CreateTenantRequest{ID: "acme", Name: "acme", Settings: sent})
	require.NoError(t, err)
	assert.Equal(t, sent, created.(*iam.Tenant).Settings)

	updated, err := h.handleUpdateTenant(ctx, client, updateTenantCall(&iam.UpdateTenantRequest{
		Settings: map[string]string{"max_users": "0"},
	}))
	require.NoError(t, err)
	want := map[string]string{"max_users": "0", "mfa_required": "true", "office": "10.0.0.0/8"}
	assert.Equal(t, want, updated.(*iam.Tenant).Settings)

	got, err := h.handleGetTenant(ctx, client, map[string]interface{}{"tenant_id": "acme"})
	require.NoError(t, err)
	assert.Equal(t, want, got.(*iam.Tenant).Settings)

	stored, err := tenants.GetTenant(tenantctx.WithTenant(ctx, "acme"), "acme")
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"office": {"10.0.0.0/8"}}, stored.Settings.NamedNetworks)
	assert.True(t, stored.Settings.MFARequired, "REST and MCP return this value")
}

// TestIAMHandler_TenantReadsAnMFARequirementStoredAlone proves a tenant stored
// with mfa_required and no policy, as REST and MCP store it, reads as
// requiring MFA.
func TestIAMHandler_TenantReadsAnMFARequirementStoredAlone(t *testing.T) {
	ctx := context.Background()
	client, tenants := newIAMServerClient(t)
	_, err := tenants.CreateTenant(tenantctx.WithTenant(ctx, "acme"), serveriam.CreateTenantOptions{
		ID: "acme", Name: "acme", Settings: &serveriam.TenantSettings{MFARequired: true},
	})
	require.NoError(t, err)

	got, err := (&iamHandler{}).handleGetTenant(ctx, client, map[string]interface{}{"tenant_id": "acme"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"max_users": "0", "mfa_required": "true"}, got.(*iam.Tenant).Settings)
}

// TestIAMHandler_TenantRefusesSettingsItsFieldsCannotHold proves a create or
// update with a value its field cannot hold is refused with an error that names the setting, and that no
// call is made.
func TestIAMHandler_TenantRefusesSettingsItsFieldsCannotHold(t *testing.T) {
	cases := map[string]struct {
		key      string
		settings interface{}
	}{
		"setting of another name":  {"sandbox_policy", map[string]string{"sandbox_policy": "required"}},
		"network not a string":     {"office", map[string]interface{}{"office": 10}},
		"max_users not a number":   {"max_users", map[string]string{"max_users": "many"}},
		"max_users over the field": {"max_users", map[string]string{"max_users": "2147483648"}},
		"mfa_required not a bool":  {"mfa_required", map[string]string{"mfa_required": "maybe"}},
		"value not a string":       {"max_users", map[string]interface{}{"max_users": 5}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			client, _ := newIAMServerClient(t)
			h := &iamHandler{}

			_, err := h.handleCreateTenant(context.Background(), client, map[string]interface{}{
				"id": "acme", "name": "acme", "settings": tc.settings,
			})
			require.ErrorContains(t, err, tc.key)

			_, err = h.handleUpdateTenant(context.Background(), client, map[string]interface{}{
				"tenant_id": "acme", "request": map[string]interface{}{"settings": tc.settings},
			})
			require.ErrorContains(t, err, tc.key)
			assert.Zero(t, client.tenantCalls, "no call may be made")
		})
	}
}
