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

package embedded

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// mockQuicBaaSForTenantUsers exposes a tenant manager and the identity store
// that creates users under its limits.
type mockQuicBaaSForTenantUsers struct {
	*mockQuicBaaSForIAM
	tenants iam.TenantManager
}

func (m *mockQuicBaaSForTenantUsers) GetTenantManager(context.Context) (iam.TenantManager, error) {
	return m.tenants, nil
}

// TestEmbeddedIAMTenant_CreateStoresSettings asserts that a create stores the
// display name, the user limit and the MFA requirement it carries.
func TestEmbeddedIAMTenant_CreateStoresSettings(t *testing.T) {
	client, mgr := newTenantClient(t)
	ctx := context.Background()

	created, err := client.Create(ctx, &iamsdk.CreateTenantRequest{
		ID:          "acme",
		Name:        "acme",
		DisplayName: "Acme Corp",
		Settings:    map[string]string{"max_users": "7", "mfa_required": "true"},
	})
	require.NoError(t, err)
	assert.Equal(t, "Acme Corp", created.DisplayName)

	stored, err := mgr.GetTenant(ctx, "acme")
	require.NoError(t, err)
	assert.Equal(t, "acme", stored.Name)
	assert.Equal(t, "Acme Corp", stored.Settings.DisplayName)
	assert.Equal(t, 7, stored.Settings.MaxUsers)
	require.NotNil(t, stored.Settings.MFAPolicy)
	assert.True(t, stored.Settings.MFAPolicy.Required)
}

// TestEmbeddedIAMTenant_UpdateAppliesOnlyTheSettingsItNames asserts that an
// update applies a present 0 or false, keeps every setting it does not name,
// and keeps the rest of the MFA policy.
func TestEmbeddedIAMTenant_UpdateAppliesOnlyTheSettingsItNames(t *testing.T) {
	seed := iam.TenantSettings{
		MaxUsers:      42,
		DisplayName:   "Acme Corp",
		SandboxPolicy: "required",
		MFAPolicy:     &iam.MFAPolicy{Required: true, GracePeriodDays: 3},
	}
	cases := map[string]struct {
		req          *iamsdk.UpdateTenantRequest
		wantMaxUsers int
		wantMFA      bool
		wantDisplay  string
	}{
		"max_users":          {&iamsdk.UpdateTenantRequest{Settings: map[string]string{"max_users": "5"}}, 5, true, "Acme Corp"},
		"max_users zero":     {&iamsdk.UpdateTenantRequest{Settings: map[string]string{"max_users": "0"}}, 0, true, "Acme Corp"},
		"mfa_required false": {&iamsdk.UpdateTenantRequest{Settings: map[string]string{"mfa_required": "false"}}, 42, false, "Acme Corp"},
		"display_name entry": {&iamsdk.UpdateTenantRequest{Settings: map[string]string{"display_name": "New"}}, 42, true, "New"},
		"all": {&iamsdk.UpdateTenantRequest{
			DisplayName: "New", Settings: map[string]string{"max_users": "9", "mfa_required": "false"},
		}, 9, false, "New"},
		"none": {&iamsdk.UpdateTenantRequest{}, 42, true, "Acme Corp"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			client, mgr := newTenantClient(t)
			ctx := context.Background()
			settings := seed
			_, err := mgr.CreateTenant(ctx, iam.CreateTenantOptions{ID: "acme", Name: "acme", Settings: &settings})
			require.NoError(t, err)

			_, err = client.Update(ctx, "acme", tc.req)
			require.NoError(t, err)

			stored, err := mgr.GetTenant(ctx, "acme")
			require.NoError(t, err)
			assert.Equal(t, tc.wantMaxUsers, stored.Settings.MaxUsers)
			assert.Equal(t, tc.wantDisplay, stored.Settings.DisplayName)
			assert.Equal(t, "required", stored.Settings.SandboxPolicy)
			require.NotNil(t, stored.Settings.MFAPolicy)
			assert.Equal(t, tc.wantMFA, stored.Settings.MFAPolicy.Required)
			assert.Equal(t, 3, stored.Settings.MFAPolicy.GracePeriodDays)
		})
	}
}

// TestEmbeddedIAMTenant_RefusesSettingsItCannotCarry asserts that a create or
// update with an unknown setting, or a value of the wrong type, is refused
// with an error that names the setting, and stores nothing.
func TestEmbeddedIAMTenant_RefusesSettingsItCannotCarry(t *testing.T) {
	cases := map[string]map[string]string{
		"theme":        {"max_users": "5", "theme": "dark"},
		"max_users":    {"max_users": "many"},
		"mfa_required": {"mfa_required": "maybe"},
	}
	for key, settings := range cases {
		t.Run(key, func(t *testing.T) {
			client, mgr := newTenantClient(t)
			ctx := context.Background()

			_, err := client.Create(ctx, &iamsdk.CreateTenantRequest{ID: "acme", Name: "acme", Settings: settings})
			require.ErrorContains(t, err, key)
			_, err = mgr.GetTenant(ctx, "acme")
			assert.True(t, iam.IsTenantNotFound(err), "a refused create stored a tenant: err = %v", err)

			_, err = mgr.CreateTenant(ctx, iam.CreateTenantOptions{
				ID: "acme", Name: "acme", Settings: &iam.TenantSettings{MaxUsers: 42, DisplayName: "Old"},
			})
			require.NoError(t, err)
			_, err = client.Update(ctx, "acme", &iamsdk.UpdateTenantRequest{DisplayName: "New", Settings: settings})
			require.ErrorContains(t, err, key)
			stored, err := mgr.GetTenant(ctx, "acme")
			require.NoError(t, err)
			assert.Equal(t, 42, stored.Settings.MaxUsers)
			assert.Equal(t, "Old", stored.Settings.DisplayName)
		})
	}
}

// TestEmbeddedIAMTenant_UserLimitHolds sets the user limit of a tenant on
// create and on update through the embedded client, and asserts that the
// embedded user client creates users up to the limit and not one more.
func TestEmbeddedIAMTenant_UserLimitHolds(t *testing.T) {
	ctx := context.Background()
	mem := iam.NewMemoryStorage()
	mgr := iam.NewDefaultTenantManager(mem)
	mgr.SetUserStorage(mem)
	tr, err := New(&mockQuicBaaSForTenantUsers{
		mockQuicBaaSForIAM: &mockQuicBaaSForIAM{store: iam.NewIdentityStore(iam.IdentityStoreOptions{
			UserStorage: mem, RoleStorage: mem, Tenants: mgr,
		})},
		tenants: mgr,
	})
	require.NoError(t, err)
	tenants, users := iamsdk.NewTenantClient(tr), iamsdk.NewUserClient(tr)
	createUser := func(n int) error {
		_, err := users.Create(ctx, "acme", &iamsdk.CreateUserRequest{
			Username: fmt.Sprintf("user%d", n), Email: fmt.Sprintf("user%d@example.com", n),
			Lifecycle: string(iam.LifecycleActive),
		})
		return err
	}

	_, err = tenants.Create(ctx, &iamsdk.CreateTenantRequest{
		ID: "acme", Name: "acme", Settings: map[string]string{"max_users": "2"},
	})
	require.NoError(t, err)
	require.NoError(t, createUser(1))
	require.NoError(t, createUser(2))
	var exceeded *iam.QuotaExceededError
	require.ErrorAs(t, createUser(3), &exceeded)

	_, err = tenants.Update(ctx, "acme", &iamsdk.UpdateTenantRequest{Settings: map[string]string{"max_users": "3"}})
	require.NoError(t, err)
	require.NoError(t, createUser(3))
	require.ErrorAs(t, createUser(4), &exceeded)
}
