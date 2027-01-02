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
	"encoding/json"
	"errors"
	"strings"
	"testing"

	secure "github.com/jeremyhahn/go-xkms/sdk/go/secure"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// newSecret returns a client secret and its stored digest.
func newSecret(t *testing.T) (plaintext, digest string) {
	t.Helper()
	plaintext, digest, err := generateClientSecret()
	if err != nil {
		t.Fatalf("generateClientSecret: %v", err)
	}
	return plaintext, digest
}

// checkInTenant runs the check, requires that it cost one derivation and
// returns its answer.
func checkInTenant(t *testing.T, m *AppManager, tenantID, clientID, secret string) (valid bool, err error) {
	t.Helper()
	derivations := countDerivations(t, func() {
		valid, err = m.ValidateClientCredentialsInTenant(context.Background(), tenantID, clientID, secret)
	})
	if derivations != 1 {
		t.Fatalf("the check cost %d derivations, want 1", derivations)
	}
	return valid, err
}

// replacingAppStorage replaces the stored record right after GetAppByTenant
// read it, so a second read sees another record than the first.
type replacingAppStorage struct {
	AppStorage
	replacement *Application
}

func (s *replacingAppStorage) GetAppByTenant(ctx context.Context, tenantID, clientID string) (*Application, error) {
	app, err := s.AppStorage.GetAppByTenant(ctx, tenantID, clientID)
	if err != nil {
		return nil, err
	}
	return app, s.UpdateApp(ctx, s.replacement)
}

// TestValidateClientCredentialsInTenant_ChecksTheRecordItRead proves the
// secret is compared with the record found in the named tenant, not with
// whatever a second read by client ID finds.
func TestValidateClientCredentialsInTenant_ChecksTheRecordItRead(t *testing.T) {
	const clientID = "portal-client"
	for _, replacementTenant := range []string{"t1", "t2"} {
		t.Run("replaced by a record of "+replacementTenant, func(t *testing.T) {
			read, readDigest := newSecret(t)
			replaced, replacedDigest := newSecret(t)
			for secret, want := range map[string]bool{read: true, replaced: false} {
				storage := NewMemoryStorage()
				if err := storage.CreateApp(context.Background(), &Application{ClientID: clientID, TenantID: "t1", ClientSecret: readDigest}); err != nil {
					t.Fatalf("CreateApp: %v", err)
				}
				m := NewAppManager(&replacingAppStorage{
					AppStorage:  storage,
					replacement: &Application{ClientID: clientID, TenantID: replacementTenant, ClientSecret: replacedDigest},
				}, nil)
				valid, err := checkInTenant(t, m, "t1", clientID, secret)
				if err != nil || valid != want {
					t.Errorf("secret of the record read = %v: got %v, %v, want %v, nil", want, valid, err, want)
				}
			}
		})
	}
}

// cancelingAppStorage ends the caller's context while GetAppByTenant reads, and
// still returns what it read.
type cancelingAppStorage struct {
	AppStorage
	cancel context.CancelFunc
}

func (s *cancelingAppStorage) GetAppByTenant(ctx context.Context, tenantID, clientID string) (*Application, error) {
	app, err := s.AppStorage.GetAppByTenant(ctx, tenantID, clientID)
	s.cancel()
	return app, err
}

// TestValidateClientCredentialsInTenant_ContextEndedDuringTheRead proves a
// caller that left while its client was read gets its context's error and
// costs no derivation, for a known and for an unknown client alike.
func TestValidateClientCredentialsInTenant_ContextEndedDuringTheRead(t *testing.T) {
	for name, newStorage := range checkedStorages() {
		t.Run(name, func(t *testing.T) {
			storage := newStorage()
			apps := newCheckedApps(t, storage)
			for client, clientID := range map[string]string{"known": apps.mine.ClientID, "unknown": "app_t1_absent"} {
				ctx, cancel := context.WithCancel(context.Background())
				m := NewAppManager(&cancelingAppStorage{AppStorage: storage, cancel: cancel}, nil)
				var valid bool
				var err error
				derivations := countDerivations(t, func() {
					valid, err = m.ValidateClientCredentialsInTenant(ctx, "t1", clientID, apps.mine.ClientSecret)
				})
				if valid || !errors.Is(err, context.Canceled) {
					t.Errorf("%s client: got %v, %v, want false, context.Canceled", client, valid, err)
				}
				if derivations != 0 {
					t.Errorf("%s client: the check cost %d derivations, want 0", client, derivations)
				}
			}
		})
	}
}

// TestValidateClientCredentialsInTenant_LogsTheRefusal proves the operator log
// names why the check refused a pair, and never the secret.
func TestValidateClientCredentialsInTenant_LogsTheRefusal(t *testing.T) {
	log := &captureLogger{}
	storage := NewBackendStorage(newMockKVStore(), WithStorageLogger(log))
	_, digest := newSecret(t)
	if err := storage.CreateApp(context.Background(), &Application{ClientID: "app_t1_known", TenantID: "t1", ClientSecret: digest}); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	m := NewAppManager(storage, nil)
	for clientID, reason := range map[string]string{
		"app_t1_known":  clientAuthReasonSecretMismatch,
		"app_t1_absent": clientAuthReasonUnknownClient,
	} {
		log.lines = nil
		if valid, err := checkInTenant(t, m, "t1", clientID, "sk_do_not_repeat"); valid || err != nil {
			t.Fatalf("%s: got %v, %v, want false, nil", clientID, valid, err)
		}
		text := strings.Join(log.lines, "\n")
		if !strings.Contains(text, reason) || strings.Contains(text, "sk_do_not_repeat") {
			t.Errorf("%s: log = %q, want the reason %q and no secret", clientID, text, reason)
		}
	}
}

// tenantStores returns the two shapes a backend store has: one store for every
// tenant, and a store of its own for each.
func tenantStores() map[string]func() interfaces.KVStore {
	return map[string]func() interfaces.KVStore{
		"one store": func() interfaces.KVStore { return newMockKVStore() },
		"a store per tenant": func() interfaces.KVStore {
			kv := newRoutingTestKV()
			kv.barrierTenant("t1")
			kv.barrierTenant("t2")
			return kv
		},
	}
}

// TestBackendStorage_GetAppByTenant_ClientIDNamingAnotherTenant proves a
// client ID that encodes tenant t1 does not hide the record t2 holds under it.
func TestBackendStorage_GetAppByTenant_ClientIDNamingAnotherTenant(t *testing.T) {
	const clientID = "app_t1_shared"
	for name, newStore := range tenantStores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			storage := NewBackendStorage(newStore())
			secrets := map[string]string{}
			for _, tenantID := range []string{"t1", "t2"} {
				plaintext, digest := newSecret(t)
				secrets[tenantID] = plaintext
				if err := storage.CreateApp(ctx, &Application{ClientID: clientID, TenantID: tenantID, ClientSecret: digest}); err != nil {
					t.Fatalf("CreateApp %s: %v", tenantID, err)
				}
			}
			m := NewAppManager(storage, nil)
			for _, tenantID := range []string{"t1", "t2"} {
				app, err := storage.GetAppByTenant(ctx, tenantID, clientID)
				if err != nil {
					t.Errorf("GetAppByTenant %s: %v", tenantID, err)
				} else if app.TenantID != tenantID {
					t.Errorf("GetAppByTenant %s returned the record of %s", tenantID, app.TenantID)
				}
				for owner, secret := range secrets {
					if valid, err := checkInTenant(t, m, tenantID, clientID, secret); err != nil || valid != (owner == tenantID) {
						t.Errorf("in %s, the secret of %s: got %v, %v", tenantID, owner, valid, err)
					}
				}
			}
		})
	}
}

// TestBackendStorage_GetAppByTenant_RecordMustMatchTheRequest proves a record
// counts only when its own tenant and client ID are the requested ones,
// whichever key it was found under.
func TestBackendStorage_GetAppByTenant_RecordMustMatchTheRequest(t *testing.T) {
	const clientID = "portal-client"
	secret, digest := newSecret(t)
	match := Application{ClientID: clientID, TenantID: "t2", ClientSecret: digest}
	wrongTenant, wrongClient := match, match
	wrongTenant.TenantID = "t1"
	wrongClient.ClientID = "other-client"

	for name, tt := range map[string]struct {
		key    string
		record Application
		found  bool
	}{
		"scoped key":                         {appKey("t2", clientID), match, true},
		"scoped key, record of a tenant":     {appKey("t2", clientID), wrongTenant, false},
		"scoped key, record of a client":     {appKey("t2", clientID), wrongClient, false},
		"legacy key":                         {legacyAppKey(clientID), match, true},
		"legacy key, record of a tenant":     {legacyAppKey(clientID), wrongTenant, false},
		"legacy key, record of a client":     {legacyAppKey(clientID), wrongClient, false},
		"scoped key of the tenant not asked": {appKey("t1", clientID), match, false},
	} {
		t.Run(name, func(t *testing.T) {
			kv := newMockKVStore()
			data, err := json.Marshal(tt.record)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			if err := kv.Put(context.Background(), tt.key, data); err != nil {
				t.Fatalf("Put: %v", err)
			}
			putRaw(t, kv, tt.record.TenantID, appTenantKey(tt.record.TenantID, tt.record.ClientID), []byte(tt.record.ClientID))
			storage := NewBackendStorage(kv)
			app, err := storage.GetAppByTenant(context.Background(), "t2", clientID)
			if tt.found != (err == nil) || (!tt.found && !dberrors.IsNotFound(err)) {
				t.Errorf("GetAppByTenant = %+v, %v, want found %v", app, err, tt.found)
			}
			if valid, err := checkInTenant(t, NewAppManager(storage, nil), "t2", clientID, secret); err != nil || valid != tt.found {
				t.Errorf("the check = %v, %v, want %v, nil", valid, err, tt.found)
			}
		})
	}
}

// scopedFaultKV fails the read of one key and serves every other.
type scopedFaultKV struct {
	guardedStoreKV
	key string
}

func (f *scopedFaultKV) Get(ctx context.Context, key string) ([]byte, error) {
	if key == f.key {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "mock.get"}
	}
	return f.guardedStoreKV.Get(ctx, key)
}

// TestBackendStorage_GetAppByTenant_FaultIsNotAMiss proves a fault on the
// tenant's own key is an error and never falls back to the legacy copy.
func TestBackendStorage_GetAppByTenant_FaultIsNotAMiss(t *testing.T) {
	kv := newMockKVStore()
	if err := NewBackendStorage(kv).CreateApp(context.Background(), &Application{ClientID: "portal-client", TenantID: "t2"}); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	storage := NewBackendStorage(&scopedFaultKV{guardedStoreKV: guardedStore(t, kv), key: appKey("t2", "portal-client")})
	if app, err := storage.GetAppByTenant(context.Background(), "t2", "portal-client"); err == nil || dberrors.IsNotFound(err) {
		t.Fatalf("GetAppByTenant = %+v, %v, want the store's fault", app, err)
	}
}

// failDerivations makes every key derivation fail with cause until the test
// ends. A test that calls it must not run in parallel.
func failDerivations(t *testing.T, cause error) {
	t.Helper()
	real := deriveKey
	t.Cleanup(func() { deriveKey = real })
	deriveKey = func(string, []byte, int) (*secure.Buffer, error) { return nil, cause }
}

// TestDerivationFailure_IsNotAWrongSecret proves a check whose key derivation
// failed is an error for every pair, so it neither reads as a refusal nor
// tells a known client from an unknown one, and its text names no cause.
func TestDerivationFailure_IsNotAWrongSecret(t *testing.T) {
	const cause = "kdf module out of order"
	for name, newStorage := range checkedStorages() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			storage := newStorage()
			apps := newCheckedApps(t, storage)
			failDerivations(t, errors.New(cause))
			for pair, tt := range map[string]struct{ clientID, secret string }{
				"valid pair":      {apps.mine.ClientID, apps.mine.ClientSecret},
				"wrong secret":    {apps.mine.ClientID, "sk_guess"},
				"unknown client":  {"app_t1_absent", "sk_guess"},
				"unusable digest": {"app_t1_unusable", "sk_guess"},
			} {
				t.Run(pair, func(t *testing.T) {
					valid, err := apps.ValidateClientCredentialsInTenant(ctx, "t1", tt.clientID, tt.secret)
					if valid || !dberrors.Is(err, dberrors.ErrUnavailable) {
						t.Errorf("ValidateClientCredentialsInTenant = %v, %v, want false and an ErrUnavailable", valid, err)
					}
					valid, storageErr := storage.ValidateClientSecret(ctx, tt.clientID, tt.secret)
					if valid || storageErr == nil || isClientCredentialRefusal(storageErr) {
						t.Errorf("ValidateClientSecret = %v, %v, want false and an error that is no refusal", valid, storageErr)
					}
					app, clientErr := apps.ValidateClient(ctx, tt.clientID, tt.secret)
					if app != nil || clientErr == nil || clientErr.Error() == "invalid client credentials" {
						t.Errorf("ValidateClient = %+v, %v, want an error that is no refusal", app, clientErr)
					}
					for _, err := range []error{err, storageErr, clientErr} {
						if err != nil && (strings.Contains(err.Error(), cause) || strings.Contains(err.Error(), tt.secret)) {
							t.Errorf("error %q names the cause or the secret", err)
						}
					}
					p := &OIDCProvider{appStorage: storage}
					assertOAuthCodes(t, clientAuthPaths(p, tt.clientID, tt.secret), ErrOAuthServerError)
				})
			}
		})
	}
}

// TestVerifyClientSecret_DerivationFailure proves the typed error, and that
// the comparisons without an error stay fail-closed.
func TestVerifyClientSecret_DerivationFailure(t *testing.T) {
	secret, digest := newSecret(t)
	cause := errors.New("kdf module out of order")
	failDerivations(t, cause)
	ok, err := verifyClientSecret(digest, secret)
	if ok || !errors.Is(err, cause) {
		t.Fatalf("verifyClientSecret = %v, %v, want false and the derivation failure", ok, err)
	}
	if text := err.Error(); strings.Contains(text, secret) || strings.Contains(text, digest) || strings.Contains(text, cause.Error()) {
		t.Fatalf("error %q names the secret, the digest or the cause", text)
	}
	if compareSecretHash(digest, secret) || compareSecretHashAt(digest, secret, kdfWorkFactor) || verifySecret(digest, secret) {
		t.Fatal("a failed derivation matched")
	}
}
