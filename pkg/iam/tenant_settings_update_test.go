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
	"encoding/json"
	"errors"
	"testing"
	"time"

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

// TestUpdateTenant_JSONNullClearsASettingAndOmissionKeepsIt proves an update
// decoded from JSON tells a null setting from an omitted one.
func TestUpdateTenant_JSONNullClearsASettingAndOmissionKeepsIt(t *testing.T) {
	ctx := context.Background()
	stored := TenantSettings{
		MaxUsers: 42, DisplayName: "Old", MFARequired: true,
		MFAPolicy:      &MFAPolicy{Required: true, GracePeriodDays: 3},
		NamedNetworks:  map[string][]string{"office": {"10.0.0.0/8"}},
		SessionTimeout: time.Hour, SessionIdleTimeout: time.Hour,
		TokenTTL: time.Hour, RefreshTokenTTL: time.Hour,
		SandboxPolicy: "required",
		WebAuthn:      &TenantWebAuthnConfig{RPID: "acme.example.com"},
		OIDC:          &TenantOIDCConfig{},
		AuthzMode:     "online",
	}
	for body, want := range map[string]func(*TenantSettings){
		`{}`:                            func(*TenantSettings) {},
		`{"webauthn":null}`:             func(s *TenantSettings) { s.WebAuthn = nil },
		`{"oidc":null}`:                 func(s *TenantSettings) { s.OIDC = nil },
		`{"named_networks":null}`:       func(s *TenantSettings) { s.NamedNetworks = nil },
		`{"mfa_policy":null}`:           func(s *TenantSettings) { s.MFAPolicy, s.MFARequired = nil, false },
		`{"max_users":null}`:            func(s *TenantSettings) { s.MaxUsers = 0 },
		`{"display_name":null}`:         func(s *TenantSettings) { s.DisplayName = "" },
		`{"session_timeout":null}`:      func(s *TenantSettings) { s.SessionTimeout = 0 },
		`{"session_idle_timeout":null}`: func(s *TenantSettings) { s.SessionIdleTimeout = 0 },
		`{"token_ttl":null}`:            func(s *TenantSettings) { s.TokenTTL = 0 },
		`{"refresh_token_ttl":null}`:    func(s *TenantSettings) { s.RefreshTokenTTL = 0 },
		`{"sandbox_policy":null}`:       func(s *TenantSettings) { s.SandboxPolicy = "" },
		`{"authz_mode":null}`:           func(s *TenantSettings) { s.AuthzMode = "" },
		`{"mfa_required":null}`: func(s *TenantSettings) {
			s.MFARequired, s.MFAPolicy = false, &MFAPolicy{GracePeriodDays: 3}
		},
		`{"mfa_policy":null,"mfa_required":true}`: func(s *TenantSettings) { s.MFAPolicy = &MFAPolicy{Required: true} },
	} {
		t.Run(body, func(t *testing.T) {
			mgr := NewDefaultTenantManager(NewMemoryStorage())
			initial, expected := stored, stored
			_, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "acme", Name: "Acme", Settings: &initial})
			require.NoError(t, err)
			var update TenantSettingsUpdate
			require.NoError(t, json.Unmarshal([]byte(body), &update))

			updated, err := mgr.UpdateTenant(ctx, "acme", UpdateTenantOptions{SettingsUpdate: &update})
			require.NoError(t, err)
			want(&expected)
			assert.Equal(t, expected, updated.Settings)
		})
	}
}

func TestTenantSettingsUpdate_RefusesJSONOfAnotherType(t *testing.T) {
	for _, body := range []string{`{"max_users":"many"}`, `{"webauthn":5}`, `[]`} {
		var update TenantSettingsUpdate
		require.Error(t, json.Unmarshal([]byte(body), &update), body)
		assert.Equal(t, TenantSettingsUpdate{}, update, body)
	}
}

// TestTenantManager_KeepsBothMFARequirementsTheSame proves the stored
// mfa_required value follows the policy, on a create and on both updates.
func TestTenantManager_KeepsBothMFARequirementsTheSame(t *testing.T) {
	ctx := context.Background()
	mgr := NewDefaultTenantManager(NewMemoryStorage())
	sent := &TenantSettings{MFAPolicy: &MFAPolicy{Required: true}}
	created, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "acme", Name: "Acme", Settings: sent})
	require.NoError(t, err)
	assert.True(t, created.Settings.MFARequired)
	assert.False(t, sent.MFARequired, "the caller's settings are not written to")

	for name, opts := range map[string]UpdateTenantOptions{
		"settings":        {Settings: &TenantSettings{MFARequired: true, MFAPolicy: &MFAPolicy{}}},
		"settings update": {SettingsUpdate: &TenantSettingsUpdate{MFAPolicy: &MFAPolicy{}}},
	} {
		updated, err := mgr.UpdateTenant(ctx, "acme", opts)
		require.NoError(t, err, name)
		assert.False(t, updated.Settings.MFARequired, name)
		_, err = mgr.UpdateTenant(ctx, "acme", UpdateTenantOptions{SettingsUpdate: &TenantSettingsUpdate{MFARequired: ptrTo(true)}})
		require.NoError(t, err, name)
	}
}

func TestTenantSettings_RequiresMFA(t *testing.T) {
	assert.False(t, (&TenantSettings{}).RequiresMFA())
	assert.True(t, (&TenantSettings{MFARequired: true}).RequiresMFA())
	assert.True(t, (&TenantSettings{MFAPolicy: &MFAPolicy{Required: true}}).RequiresMFA())
	assert.False(t, (&TenantSettings{MFARequired: true, MFAPolicy: &MFAPolicy{}}).RequiresMFA())
}

// TestModifyTenant_KeepsSelfRegistrationChangedInPlace proves a change that
// writes into the stored self-registration does not store it.
func TestModifyTenant_KeepsSelfRegistrationChangedInPlace(t *testing.T) {
	ctx := context.Background()
	for name, storage := range map[string]interface {
		TenantStorage
		tenantModifier
	}{
		"memory":  NewMemoryStorage(),
		"backend": NewBackendStorage(newRoutingTestKV()),
	} {
		t.Run(name, func(t *testing.T) {
			want := TenantSelfRegistration{ID: "reg-1", Holder: "broker-1", State: SelfRegistrationFinishing}
			registration := want
			require.NoError(t, storage.CreateTenant(ctx, &Tenant{ID: "acme", Name: "Acme", SelfRegistration: &registration}))

			modified, err := storage.ModifyTenant(ctx, "acme", func(tenant *Tenant) {
				tenant.Name = "New"
				tenant.SelfRegistration.Holder = "broker-2"
				tenant.SelfRegistration.State = ""
			})
			require.NoError(t, err)
			stored, err := storage.GetTenant(ctx, "acme")
			require.NoError(t, err)
			for _, tenant := range []*Tenant{modified, stored} {
				assert.Equal(t, "New", tenant.Name)
				require.NotNil(t, tenant.SelfRegistration)
				assert.Equal(t, want, *tenant.SelfRegistration)
			}
		})
	}
}

// plainTenantStorage has the TenantStorage methods and no other capability.
type plainTenantStorage struct {
	TenantStorage
	updateErr error
}

func (s plainTenantStorage) UpdateTenant(ctx context.Context, tenant *Tenant) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	return s.TenantStorage.UpdateTenant(ctx, tenant)
}

// TestUpdateTenant_StorageWithoutTheModifyCapability proves a storage that
// implements TenantStorage alone still updates single settings.
func TestUpdateTenant_StorageWithoutTheModifyCapability(t *testing.T) {
	ctx := context.Background()
	storage := plainTenantStorage{TenantStorage: NewMemoryStorage()}
	_, modifies := any(storage).(tenantModifier)
	require.False(t, modifies)
	mgr := NewDefaultTenantManager(storage)
	_, err := mgr.CreateTenant(ctx, CreateTenantOptions{
		ID: "acme", Name: "Acme", Settings: &TenantSettings{DisplayName: "Acme Corp"},
	})
	require.NoError(t, err)

	update := UpdateTenantOptions{SettingsUpdate: &TenantSettingsUpdate{MaxUsers: ptrTo(7)}}
	_, err = mgr.UpdateTenant(ctx, "acme", update)
	require.NoError(t, err)
	stored, err := mgr.GetTenant(ctx, "acme")
	require.NoError(t, err)
	assert.Equal(t, 7, stored.Settings.MaxUsers)
	assert.Equal(t, "Acme Corp", stored.Settings.DisplayName)

	failed := errors.New("storage refused the write")
	storage.updateErr = failed
	_, err = NewDefaultTenantManager(storage).UpdateTenant(ctx, "acme", update)
	require.ErrorIs(t, err, failed)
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
