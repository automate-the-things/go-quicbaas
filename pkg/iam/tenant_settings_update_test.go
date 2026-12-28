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

package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ptrTo returns a pointer to v, the way a request names a setting it changes.
func ptrTo[T any](v T) *T { return &v }

// interleavedKV runs between once, after a caller read a record and before
// that caller's first swap, so a test places a second writer exactly there.
type interleavedKV struct {
	*routingTestKV
	between func()
}

func (k *interleavedKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if run := k.between; run != nil {
		k.between = nil
		run()
	}
	return k.routingTestKV.CompareAndSwap(ctx, key, expected, next)
}

func TestUpdateTenant_ConcurrentUpdatesOfDifferentSettingsKeepBoth(t *testing.T) {
	ctx := context.Background()
	kv := &interleavedKV{routingTestKV: newRoutingTestKV()}
	mgr := NewDefaultTenantManager(NewBackendStorage(kv))
	_, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "acme", Name: "Acme"})
	require.NoError(t, err)

	kv.between = func() {
		_, otherErr := mgr.UpdateTenant(ctx, "acme", UpdateTenantOptions{
			SettingsUpdate: &TenantSettingsUpdate{DisplayName: ptrTo("Acme Corp")},
		})
		require.NoError(t, otherErr)
	}
	updated, err := mgr.UpdateTenant(ctx, "acme", UpdateTenantOptions{
		SettingsUpdate: &TenantSettingsUpdate{MaxUsers: ptrTo(7)},
	})
	require.NoError(t, err)
	require.Nil(t, kv.between, "the second writer ran")

	stored, err := mgr.GetTenant(ctx, "acme")
	require.NoError(t, err)
	for _, tenant := range []*Tenant{updated, stored} {
		assert.Equal(t, 7, tenant.Settings.MaxUsers)
		assert.Equal(t, "Acme Corp", tenant.Settings.DisplayName)
	}
}

func TestUpdateTenant_ParallelUpdatesOfDifferentSettingsKeepBoth(t *testing.T) {
	ctx := context.Background()
	for name, storage := range map[string]TenantStorage{
		"memory":  NewMemoryStorage(),
		"backend": NewBackendStorage(newRoutingTestKV()),
	} {
		t.Run(name, func(t *testing.T) {
			mgr := NewDefaultTenantManager(storage)
			_, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "acme", Name: "Acme"})
			require.NoError(t, err)

			updates := []*TenantSettingsUpdate{
				{MaxUsers: ptrTo(7)},
				{DisplayName: ptrTo("Acme Corp")},
			}
			errs := make(chan error, len(updates))
			for _, update := range updates {
				go func() {
					_, updateErr := mgr.UpdateTenant(ctx, "acme", UpdateTenantOptions{SettingsUpdate: update})
					errs <- updateErr
				}()
			}
			for range updates {
				require.NoError(t, <-errs)
			}

			stored, err := mgr.GetTenant(ctx, "acme")
			require.NoError(t, err)
			assert.Equal(t, 7, stored.Settings.MaxUsers)
			assert.Equal(t, "Acme Corp", stored.Settings.DisplayName)
		})
	}
}

func TestUpdateTenant_SettingsUpdateAppliesPresentValuesOnly(t *testing.T) {
	ctx := context.Background()
	stored := TenantSettings{
		MaxUsers:      42,
		DisplayName:   "Old",
		MFARequired:   true,
		MFAPolicy:     &MFAPolicy{Required: true, AllowedMethods: []MFAMethod{MFAMethodTOTP}},
		NamedNetworks: map[string][]string{"office": {"10.0.0.0/8"}},
		SandboxPolicy: "required",
	}
	for _, tc := range []struct {
		name   string
		update TenantSettingsUpdate
		want   func(*TenantSettings)
	}{
		{"nothing set", TenantSettingsUpdate{}, func(*TenantSettings) {}},
		{"zero, false and empty are applied",
			TenantSettingsUpdate{MaxUsers: ptrTo(0), MFARequired: ptrTo(false), DisplayName: ptrTo("")},
			func(s *TenantSettings) {
				s.MaxUsers, s.MFARequired, s.DisplayName = 0, false, ""
				s.MFAPolicy = &MFAPolicy{AllowedMethods: []MFAMethod{MFAMethodTOTP}}
			}},
		{"a policy keeps its own required value",
			TenantSettingsUpdate{MFARequired: ptrTo(false), MFAPolicy: &MFAPolicy{Required: true}},
			func(s *TenantSettings) {
				s.MFARequired = false
				s.MFAPolicy = &MFAPolicy{Required: true}
			}},
		{"networks are replaced",
			TenantSettingsUpdate{NamedNetworks: map[string][]string{"vpn": {"172.16.0.0/12"}}},
			func(s *TenantSettings) { s.NamedNetworks = map[string][]string{"vpn": {"172.16.0.0/12"}} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := NewDefaultTenantManager(NewMemoryStorage())
			initial, want := stored, stored
			_, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "acme", Name: "Acme", Settings: &initial})
			require.NoError(t, err)

			updated, err := mgr.UpdateTenant(ctx, "acme", UpdateTenantOptions{SettingsUpdate: &tc.update})
			require.NoError(t, err)
			tc.want(&want)
			assert.Equal(t, want, updated.Settings)
			assert.Equal(t, "Acme", updated.Name)
		})
	}
}

func TestUpdateTenant_SettingsUpdateRefusesInvalidWebAuthnOverride(t *testing.T) {
	ctx := context.Background()
	mgr := NewDefaultTenantManager(NewMemoryStorage())
	_, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "acme", Name: "Acme"})
	require.NoError(t, err)

	_, err = mgr.UpdateTenant(ctx, "acme", UpdateTenantOptions{SettingsUpdate: &TenantSettingsUpdate{
		MaxUsers: ptrTo(7),
		WebAuthn: &TenantWebAuthnConfig{RPOrigins: []string{"https://"}},
	}})
	require.Error(t, err)

	stored, err := mgr.GetTenant(ctx, "acme")
	require.NoError(t, err)
	assert.Zero(t, stored.Settings.MaxUsers)
}
