// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"errors"
	"strings"
	"testing"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// legacyDigest is a stored client secret in the form the current KDF replaced:
// it authenticates nothing until the secret is rotated.
const legacyDigest = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

// checkedApps is an AppManager holding one client in tenant t1, one in t2 and
// one in t1 whose stored secret can authenticate nothing.
type checkedApps struct {
	*AppManager
	mine, foreign *Application
}

func newCheckedApps(t *testing.T, storage AppStorage) *checkedApps {
	t.Helper()
	ctx := context.Background()
	m := NewAppManager(storage, nil)
	register := func(tenantID string) *Application {
		app, err := m.RegisterApp(ctx, tenantID, RegisterAppOptions{
			Name: "app of " + tenantID, RedirectURIs: []string{"https://app.example/callback"},
		})
		if err != nil {
			t.Fatalf("RegisterApp %s: %v", tenantID, err)
		}
		return app
	}
	apps := &checkedApps{AppManager: m, mine: register("t1"), foreign: register("t2")}
	if err := storage.CreateApp(ctx, &Application{ClientID: "app_t1_unusable", TenantID: "t1", ClientSecret: legacyDigest}); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	return apps
}

func checkedStorages() map[string]func() AppStorage {
	return map[string]func() AppStorage{
		"memory":  func() AppStorage { return NewMemoryStorage() },
		"backend": func() AppStorage { return NewBackendStorage(newMockKVStore()) },
	}
}

// TestValidateClientCredentialsInTenant_RefusalsAreOneAnswer proves every pair
// that does not authenticate in the tenant gives false, no error, and costs
// the one derivation a valid pair costs.
func TestValidateClientCredentialsInTenant_RefusalsAreOneAnswer(t *testing.T) {
	for name, newStorage := range checkedStorages() {
		t.Run(name, func(t *testing.T) {
			apps := newCheckedApps(t, newStorage())
			tests := []struct {
				name, tenantID, clientID, secret string
				want                             bool
			}{
				{"valid pair", "t1", apps.mine.ClientID, apps.mine.ClientSecret, true},
				{"wrong secret", "t1", apps.mine.ClientID, "sk_guess", false},
				{"unknown client", "t1", "app_t1_absent", apps.mine.ClientSecret, false},
				{"client of another tenant", "t1", apps.foreign.ClientID, apps.foreign.ClientSecret, false},
				{"client whose stored secret is unusable", "t1", "app_t1_unusable", "sk_guess", false},
			}
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					var valid bool
					var err error
					derivations := countDerivations(t, func() {
						valid, err = apps.ValidateClientCredentialsInTenant(context.Background(), tt.tenantID, tt.clientID, tt.secret)
					})
					if err != nil || valid != tt.want {
						t.Fatalf("ValidateClientCredentialsInTenant = %v, %v, want %v, nil", valid, err, tt.want)
					}
					if derivations != 1 {
						t.Fatalf("the check cost %d derivations, want 1", derivations)
					}
				})
			}
		})
	}
}

// TestValidateClientCredentialsInTenant_NoTenantIsInvalidInput proves a check
// that names no tenant gives no verdict, whatever the pair and even when the
// store is out.
func TestValidateClientCredentialsInTenant_NoTenantIsInvalidInput(t *testing.T) {
	storages := checkedStorages()
	storages["backend, store outage"] = nil
	for name, newStorage := range storages {
		t.Run(name, func(t *testing.T) {
			clientID, secret := "app_t2_any", "sk_do_not_repeat"
			var m *AppManager
			if newStorage == nil {
				m = NewAppManager(NewBackendStorage(&failingKVStore{KVStore: newMockKVStore(),
					err: &dberrors.QBError{Code: dberrors.ErrInternal, Op: "mock.get"}}), nil)
			} else {
				apps := newCheckedApps(t, newStorage())
				m, clientID, secret = apps.AppManager, apps.foreign.ClientID, apps.foreign.ClientSecret
			}
			for _, presented := range []string{secret, "sk_guess"} {
				var valid bool
				var err error
				derivations := countDerivations(t, func() {
					valid, err = m.ValidateClientCredentialsInTenant(context.Background(), "", clientID, presented)
				})
				var qbErr *dberrors.QBError
				if valid || !errors.As(err, &qbErr) || qbErr.Code != dberrors.ErrInvalidInput {
					t.Fatalf("got %v, %v, want false and an ErrInvalidInput", valid, err)
				}
				if strings.Contains(err.Error(), presented) {
					t.Fatal("the error text repeats the client secret")
				}
				if derivations != 0 {
					t.Fatalf("the refusal cost %d derivations, want 0", derivations)
				}
			}
		})
	}
}

// TestValidateClientCredentialsInTenant_SameClientIDInTwoTenants proves the
// secret checked is the secret of the application the named tenant holds: two
// tenants hold one client ID with different secrets, and each tenant's secret
// authenticates in that tenant only, for the one derivation every answer costs.
// The client ID encodes no tenant, so only the named tenant can tell the two
// records apart.
func TestValidateClientCredentialsInTenant_SameClientIDInTwoTenants(t *testing.T) {
	storages := map[string]func() AppStorage{
		"backend, one store": func() AppStorage { return NewBackendStorage(newMockKVStore()) },
		"backend, a store per tenant": func() AppStorage {
			kv := newRoutingTestKV()
			kv.barrierTenant("t1")
			kv.barrierTenant("t2")
			return NewBackendStorage(kv)
		},
	}
	const clientID = "portal-client"
	secrets := map[string]string{}
	for name, newStorage := range storages {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			storage := newStorage()
			for _, tenantID := range []string{"t1", "t2"} {
				plaintext, hashed, err := generateClientSecret()
				if err != nil {
					t.Fatalf("generateClientSecret: %v", err)
				}
				secrets[tenantID] = plaintext
				if err := storage.CreateApp(ctx, &Application{ClientID: clientID, TenantID: tenantID, Name: "portal of " + tenantID, ClientSecret: hashed}); err != nil {
					t.Fatalf("CreateApp %s: %v", tenantID, err)
				}
			}
			m := NewAppManager(storage, nil)
			for _, tenantID := range []string{"t1", "t2"} {
				for owner, secret := range secrets {
					want := owner == tenantID
					var valid bool
					var err error
					derivations := countDerivations(t, func() {
						valid, err = m.ValidateClientCredentialsInTenant(ctx, tenantID, clientID, secret)
					})
					if err != nil || valid != want {
						t.Fatalf("in %s, the secret of %s: ValidateClientCredentialsInTenant = %v, %v, want %v, nil", tenantID, owner, valid, err, want)
					}
					if derivations != 1 {
						t.Fatalf("in %s, the secret of %s: the check cost %d derivations, want 1", tenantID, owner, derivations)
					}
				}
			}
		})
	}
}

func TestValidateClientCredentialsInTenant_FollowsRotation(t *testing.T) {
	for name, newStorage := range checkedStorages() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			apps := newCheckedApps(t, newStorage())
			rotated, err := apps.RotateSecretInTenant(ctx, "t1", apps.mine.ClientID)
			if err != nil {
				t.Fatalf("RotateSecretInTenant: %v", err)
			}
			for secret, want := range map[string]bool{rotated.ClientSecret: true, apps.mine.ClientSecret: false} {
				valid, err := apps.ValidateClientCredentialsInTenant(ctx, "t1", apps.mine.ClientID, secret)
				if err != nil || valid != want {
					t.Fatalf("after rotation: got %v, %v, want %v, nil", valid, err, want)
				}
			}
		})
	}
}

func TestValidateClientCredentialsInTenant_CorruptRecordIsNotValid(t *testing.T) {
	kv := newMockKVStore()
	if err := kv.Put(appTenantContext(context.Background(), "t1"), appKey("t1", "app_t1_corrupt"), []byte("{not json")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	m := NewAppManager(NewBackendStorage(kv), nil)

	var valid bool
	var err error
	derivations := countDerivations(t, func() {
		valid, err = m.ValidateClientCredentialsInTenant(context.Background(), "t1", "app_t1_corrupt", "sk_guess")
	})
	if err != nil || valid || derivations != 1 {
		t.Fatalf("got %v, %v after %d derivations, want false, nil after 1", valid, err, derivations)
	}
}

// TestValidateClientCredentialsInTenant_FailureIsAnError proves a check that
// could not be made is an error, never "not valid", and does not repeat the
// secret.
func TestValidateClientCredentialsInTenant_FailureIsAnError(t *testing.T) {
	const secret = "sk_do_not_repeat"
	outage := &failingKVStore{KVStore: newMockKVStore(), err: &dberrors.QBError{Code: dberrors.ErrInternal, Op: "mock.get"}}
	t.Run("store outage", func(t *testing.T) {
		m := NewAppManager(NewBackendStorage(outage), nil)
		var valid bool
		var err error
		derivations := countDerivations(t, func() {
			valid, err = m.ValidateClientCredentialsInTenant(context.Background(), "t1", "app_t1_any", secret)
		})
		var qbErr *dberrors.QBError
		if valid || !errors.As(err, &qbErr) || qbErr.Code != dberrors.ErrUnavailable {
			t.Fatalf("got %v, %v, want false and an ErrUnavailable", valid, err)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatal("the error text repeats the client secret")
		}
		if derivations != 0 {
			t.Fatalf("an outage cost %d derivations, want 0", derivations)
		}
	})

	for name, newStorage := range checkedStorages() {
		t.Run("canceled context, "+name, func(t *testing.T) {
			apps := newCheckedApps(t, newStorage())
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			valid, err := apps.ValidateClientCredentialsInTenant(ctx, "t1", apps.mine.ClientID, apps.mine.ClientSecret)
			if valid || !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v, %v, want false, context.Canceled", valid, err)
			}
		})
		t.Run("empty secret, "+name, func(t *testing.T) {
			apps := newCheckedApps(t, newStorage())
			valid, err := apps.ValidateClientCredentialsInTenant(context.Background(), "t1", apps.mine.ClientID, "")
			if valid || !errors.Is(err, ErrSecretEmpty) {
				t.Fatalf("got %v, %v, want false, ErrSecretEmpty", valid, err)
			}
		})
	}
}
