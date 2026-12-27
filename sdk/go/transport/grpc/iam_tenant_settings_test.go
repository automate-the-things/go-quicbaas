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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	grpclib "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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

func (c *iamServerClient) CreateUser(ctx context.Context, in *iampb.CreateUserRequest, _ ...grpclib.CallOption) (*iampb.User, error) {
	return c.server.CreateUser(tenantctx.WithTenant(ctx, "acme"), in)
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

// TestIAMHandler_TenantUserLimitHolds sets the user limit on create and on
// update through the SDK's gRPC handler, and proves the server then creates
// users up to the limit and not one more.
func TestIAMHandler_TenantUserLimitHolds(t *testing.T) {
	ctx := context.Background()
	client, _ := newIAMServerClient(t)
	h := &iamHandler{}
	createUser := func(n int) codes.Code {
		_, err := client.CreateUser(ctx, &iampb.CreateUserRequest{
			TenantId: "acme", Username: fmt.Sprintf("user%d", n), Email: fmt.Sprintf("user%d@example.com", n),
			Lifecycle: string(serveriam.LifecycleActive),
		})
		return status.Code(err)
	}

	_, err := h.handleCreateTenant(ctx, client, &iam.CreateTenantRequest{
		ID: "acme", Name: "acme", Settings: map[string]string{"max_users": "2"},
	})
	require.NoError(t, err)
	require.Equal(t, codes.OK, createUser(1))
	require.Equal(t, codes.OK, createUser(2))
	require.Equal(t, codes.ResourceExhausted, createUser(3))

	_, err = h.handleUpdateTenant(ctx, client, updateTenantCall(&iam.UpdateTenantRequest{
		Settings: map[string]string{"max_users": "3"},
	}))
	require.NoError(t, err)
	require.Equal(t, codes.OK, createUser(3))
	require.Equal(t, codes.ResourceExhausted, createUser(4))
}

// TestIAMHandler_TenantRefusesSettingsWithoutAField proves a create or update
// with a setting the tenant message has no field for, or a value its field
// cannot hold, is refused with an error that names the setting, and that no
// call is made.
func TestIAMHandler_TenantRefusesSettingsWithoutAField(t *testing.T) {
	cases := map[string]struct {
		key      string
		settings interface{}
	}{
		"unknown setting":          {"office", map[string]string{"max_users": "5", "office": "10.0.0.0/8"}},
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
