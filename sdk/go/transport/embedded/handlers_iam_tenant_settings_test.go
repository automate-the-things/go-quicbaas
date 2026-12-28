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
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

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
// update with a value of the wrong type is refused with an error that names
// the setting, and stores nothing.
func TestEmbeddedIAMTenant_RefusesSettingsItCannotCarry(t *testing.T) {
	cases := map[string]map[string]string{
		"max_users":      {"max_users": "many"},
		"mfa_required":   {"mfa_required": "maybe"},
		"sandbox_policy": {"sandbox_policy": "required"},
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
			assert.Empty(t, stored.Settings.NamedNetworks)
		})
	}
}

// TestEmbeddedIAMTenant_ListsOnlyTheTenantsOfTheCaller asserts that a tenant
// caller lists its own tenant, whatever the page size and the order of the
// stored tenants, and that the system tenant lists every tenant.
func TestEmbeddedIAMTenant_ListsOnlyTheTenantsOfTheCaller(t *testing.T) {
	client, mgr := newTenantClient(t)
	host := context.Background()
	for _, id := range []string{"acme", "globex"} {
		_, err := mgr.CreateTenant(host, iam.CreateTenantOptions{
			ID: id, Name: id, Settings: &iam.TenantSettings{MaxUsers: 42},
		})
		require.NoError(t, err)
	}
	for caller, tc := range map[string]struct {
		ctx  context.Context
		want []string
	}{
		"acme":    {tenantctx.WithTenant(host, "acme"), []string{"acme"}},
		"globex":  {tenantctx.WithTenant(host, "globex"), []string{"globex"}},
		"unknown": {tenantctx.WithTenant(host, "initech"), []string{}},
		"system":  {tenantctx.WithSystem(host), []string{"acme", "globex"}},
		"host":    {host, []string{"acme", "globex"}},
	} {
		for _, pageSize := range []int{0, 1, 10} {
			listed, err := client.List(tc.ctx, &iamsdk.ListTenantsRequest{PageSize: pageSize})
			require.NoError(t, err, caller)
			ids := make([]string, 0, len(listed.Tenants))
			for _, tenant := range listed.Tenants {
				ids = append(ids, tenant.ID)
			}
			if pageSize == 1 && len(tc.want) > 1 {
				require.Len(t, ids, 1, caller)
				assert.Subset(t, tc.want, ids, caller)
				continue
			}
			assert.ElementsMatch(t, tc.want, ids, "%s, page size %d", caller, pageSize)
		}
	}
}

// TestEmbeddedIAMTenant_ReportsAnMFARequirementStoredAlone asserts that a
// tenant stored with mfa_required and no policy, as REST and MCP store it,
// reads as requiring MFA, and that a create stores both.
func TestEmbeddedIAMTenant_ReportsAnMFARequirementStoredAlone(t *testing.T) {
	client, mgr := newTenantClient(t)
	ctx := context.Background()
	_, err := mgr.CreateTenant(ctx, iam.CreateTenantOptions{
		ID: "acme", Name: "acme", Settings: &iam.TenantSettings{MFARequired: true},
	})
	require.NoError(t, err)
	got, err := client.Get(ctx, "acme")
	require.NoError(t, err)
	assert.Equal(t, "true", got.Settings["mfa_required"])

	_, err = client.Create(ctx, &iamsdk.CreateTenantRequest{
		ID: "globex", Name: "globex", Settings: map[string]string{"mfa_required": "true"},
	})
	require.NoError(t, err)
	stored, err := mgr.GetTenant(ctx, "globex")
	require.NoError(t, err)
	assert.True(t, stored.Settings.MFARequired)
}

// TestEmbeddedIAMTenant_SettingsRoundTrip asserts that the responses of a
// create, update, get and list carry max_users, mfa_required and the named
// networks, and that an update keeps the networks it does not name.
func TestEmbeddedIAMTenant_SettingsRoundTrip(t *testing.T) {
	client, mgr := newTenantClient(t)
	ctx := context.Background()
	sent := map[string]string{"max_users": "7", "mfa_required": "true", "office": "10.0.0.0/8"}

	created, err := client.Create(ctx, &iamsdk.CreateTenantRequest{ID: "acme", Name: "acme", Settings: sent})
	require.NoError(t, err)
	assert.Equal(t, sent, created.Settings)

	updated, err := client.Update(ctx, "acme", &iamsdk.UpdateTenantRequest{Settings: map[string]string{"max_users": "0"}})
	require.NoError(t, err)
	want := map[string]string{"max_users": "0", "mfa_required": "true", "office": "10.0.0.0/8"}
	assert.Equal(t, want, updated.Settings)

	got, err := client.Get(ctx, "acme")
	require.NoError(t, err)
	assert.Equal(t, want, got.Settings)
	listed, err := client.List(ctx, &iamsdk.ListTenantsRequest{PageSize: 10})
	require.NoError(t, err)
	require.Len(t, listed.Tenants, 1)
	assert.Equal(t, want, listed.Tenants[0].Settings)

	stored, err := mgr.GetTenant(ctx, "acme")
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"office": {"10.0.0.0/8"}}, stored.Settings.NamedNetworks)
}

// TestEmbeddedIAMTenant_ParallelUpdatesKeepEachOther asserts that updates of
// different settings made at the same time are all stored.
func TestEmbeddedIAMTenant_ParallelUpdatesKeepEachOther(t *testing.T) {
	client, mgr := newTenantClient(t)
	ctx := context.Background()
	_, err := mgr.CreateTenant(ctx, iam.CreateTenantOptions{ID: "acme", Name: "acme"})
	require.NoError(t, err)

	requests := []*iamsdk.UpdateTenantRequest{
		{Settings: map[string]string{"max_users": "9"}},
		{Settings: map[string]string{"mfa_required": "true"}},
		{DisplayName: "Acme Corp"},
	}
	var wg sync.WaitGroup
	errs := make([]error, len(requests))
	for i, req := range requests {
		wg.Go(func() { _, errs[i] = client.Update(ctx, "acme", req) })
	}
	wg.Wait()
	require.NoError(t, errors.Join(errs...))

	got, err := client.Get(ctx, "acme")
	require.NoError(t, err)
	assert.Equal(t, "Acme Corp", got.DisplayName)
	assert.Equal(t, map[string]string{"max_users": "9", "mfa_required": "true"}, got.Settings)
}

// TestEmbeddedIAMTenant_TargetsOnlyTheCallersTenant asserts that a caller
// bound to a tenant administers that tenant and no other, as on gRPC, and that
// a refused call leaves the stored records as they were.
func TestEmbeddedIAMTenant_TargetsOnlyTheCallersTenant(t *testing.T) {
	client, mgr := newTenantClient(t)
	host := context.Background()
	for _, id := range []string{"acme", "globex"} {
		_, err := mgr.CreateTenant(host, iam.CreateTenantOptions{
			ID: id, Name: id, Settings: &iam.TenantSettings{MaxUsers: 42, DisplayName: "Old"},
		})
		require.NoError(t, err)
	}
	before, err := mgr.GetTenant(host, "globex")
	require.NoError(t, err)
	ctx := tenantctx.WithTenant(host, "acme")
	change := &iamsdk.UpdateTenantRequest{DisplayName: "New", Settings: map[string]string{"max_users": "1"}}

	refused := map[string]func() error{
		"get":    func() error { _, err := client.Get(ctx, "globex"); return err },
		"update": func() error { _, err := client.Update(ctx, "globex", change); return err },
		"delete": func() error { return client.Delete(ctx, "globex") },
		"create": func() error {
			_, err := client.Create(ctx, &iamsdk.CreateTenantRequest{ID: "initech", Name: "initech"})
			return err
		},
	}
	for verb, call := range refused {
		var cross *tenantctx.CrossTenantError
		require.ErrorAs(t, call(), &cross, verb)
		assert.Equal(t, "acme", cross.CallerTenant, verb)
	}
	after, err := mgr.GetTenant(host, "globex")
	require.NoError(t, err)
	assert.Equal(t, before, after)
	_, err = mgr.GetTenant(host, "initech")
	assert.True(t, iam.IsTenantNotFound(err), "a refused create stored a tenant: err = %v", err)

	updated, err := client.Update(ctx, "acme", change)
	require.NoError(t, err)
	assert.Equal(t, "New", updated.DisplayName)
	_, err = client.Get(ctx, "acme")
	require.NoError(t, err)
	require.NoError(t, client.Delete(ctx, "acme"))

	generated, err := client.Create(host, &iamsdk.CreateTenantRequest{Name: "hooli"})
	require.NoError(t, err)
	assert.NotEmpty(t, generated.ID)
	assert.False(t, tenantctx.IsSystem(generated.ID))
}
