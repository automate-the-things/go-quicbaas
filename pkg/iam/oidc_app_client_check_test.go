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
	"testing"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// clientCheckStores is every app store the client check runs on.
func clientCheckStores() map[string]AppStorage {
	return map[string]AppStorage{
		"memory":  NewMemoryStorage(),
		"backend": NewBackendStorage(newRoutingTestKV()),
	}
}

func registerCheckApp(t *testing.T, mgr *AppManager, tenantID string) *Application {
	t.Helper()
	app, err := mgr.RegisterApp(context.Background(), tenantID, RegisterAppOptions{
		Name:          "svc",
		GrantTypes:    []string{GrantTypeClientCredentials, GrantTypeAuthorizationCode},
		RedirectURIs:  []string{"https://app.example/cb"},
		ResponseTypes: []string{"code"},
	})
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	return app
}

func setAppEnabled(t *testing.T, mgr *AppManager, app *Application, enabled bool) *Application {
	t.Helper()
	updated, err := mgr.UpdateAppInTenant(context.Background(), app.TenantID, app.ClientID, UpdateAppOptions{Enabled: &enabled})
	if err != nil {
		t.Fatalf("UpdateAppInTenant enabled=%v: %v", enabled, err)
	}
	return updated
}

func assertClientCheck(t *testing.T, mgr *AppManager, ctx context.Context, what, clientID, secret string, want bool) {
	t.Helper()
	got, err := mgr.CheckClientCredentials(ctx, clientID, secret)
	if err != nil {
		t.Errorf("%s: error = %v, want an answer", what, err)
	}
	if got != want {
		t.Errorf("%s: valid = %v, want %v", what, got, want)
	}
}

func TestCheckClientCredentials_Answers(t *testing.T) {
	t.Parallel()
	for name, store := range clientCheckStores() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mgr := NewAppManager(store, nil)
			own := registerCheckApp(t, mgr, "tenant-1")
			disabled := registerCheckApp(t, mgr, "tenant-1")
			setAppEnabled(t, mgr, disabled, false)
			foreign := registerCheckApp(t, mgr, "tenant-2")

			ctx := tenantctx.WithTenant(context.Background(), "tenant-1")
			assertClientCheck(t, mgr, ctx, "own client", own.ClientID, own.ClientSecret, true)
			assertClientCheck(t, mgr, ctx, "wrong secret", own.ClientID, "wrong", false)
			assertClientCheck(t, mgr, ctx, "unknown client", "app_unknown", own.ClientSecret, false)
			assertClientCheck(t, mgr, ctx, "disabled client", disabled.ClientID, disabled.ClientSecret, false)
			assertClientCheck(t, mgr, ctx, "another tenant's client", foreign.ClientID, foreign.ClientSecret, false)

			system := tenantctx.WithSystem(context.Background())
			assertClientCheck(t, mgr, system, "system caller", foreign.ClientID, foreign.ClientSecret, true)
			assertClientCheck(t, mgr, system, "system caller, wrong secret", foreign.ClientID, "wrong", false)
			assertClientCheck(t, mgr, system, "system caller, disabled client", disabled.ClientID, disabled.ClientSecret, false)

			rotated, err := mgr.RotateSecretInTenant(ctx, "tenant-1", own.ClientID)
			if err != nil {
				t.Fatalf("RotateSecretInTenant: %v", err)
			}
			assertClientCheck(t, mgr, ctx, "new secret", own.ClientID, rotated.ClientSecret, true)
			assertClientCheck(t, mgr, ctx, "old secret", own.ClientID, own.ClientSecret, false)
		})
	}
}

// erringSecretStorage fails the secret check, the read after it, or both.
type erringSecretStorage struct {
	AppStorage
	validateErr, getErr error
}

func (s erringSecretStorage) ValidateClientSecret(context.Context, string, string) (bool, error) {
	return s.validateErr == nil, s.validateErr
}

func (s erringSecretStorage) GetApp(context.Context, string) (*Application, error) {
	return nil, s.getErr
}

// TestCheckClientCredentials_FailedCheckIsNotARefusal separates an error about
// the client, which is the refusal, from a check that could not be made.
func TestCheckClientCredentials_FailedCheckIsNotARefusal(t *testing.T) {
	t.Parallel()
	outage := dberrors.New(dberrors.ErrInternal, "mock.get", "store down")
	missing := dberrors.New(dberrors.ErrNotFound, "mock.get", "no such client")
	cases := map[string]struct {
		store erringSecretStorage
		want  dberrors.ErrorCode // zero means the plain refusal
	}{
		"outage in the secret check":  {erringSecretStorage{validateErr: outage}, dberrors.ErrUnavailable},
		"outage in the tenant check":  {erringSecretStorage{getErr: outage}, dberrors.ErrUnavailable},
		"cancelled":                   {erringSecretStorage{validateErr: context.Canceled}, dberrors.ErrCanceled},
		"deadline":                    {erringSecretStorage{validateErr: context.DeadlineExceeded}, dberrors.ErrDeadlineExceeded},
		"client deleted between":      {erringSecretStorage{getErr: missing}, 0},
		"corrupt record":              {erringSecretStorage{validateErr: &appRecordCorruptError{ClientID: "c", Cause: errors.New("bad json")}}, 0},
		"secret needs rotation":       {erringSecretStorage{validateErr: ErrSecretRotationRequired}, 0},
		"stored secret hash is wrong": {erringSecretStorage{validateErr: ErrSecretHashMalformed}, 0},
	}
	ctx := tenantctx.WithTenant(context.Background(), "tenant-1")
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			valid, err := NewAppManager(tc.store, nil).CheckClientCredentials(ctx, "c", "s")
			if valid {
				t.Fatal("a failed check must never answer valid")
			}
			if tc.want == 0 {
				if err != nil {
					t.Fatalf("error = %v, want the plain refusal", err)
				}
				return
			}
			var qerr *dberrors.QBError
			if !errors.As(err, &qerr) || qerr.Code != tc.want {
				t.Fatalf("error = %v, want code %v", err, tc.want)
			}
		})
	}
}

func TestCheckClientCredentials_RefusesABadCall(t *testing.T) {
	t.Parallel()
	mgr := NewAppManager(NewMemoryStorage(), nil)
	app := registerCheckApp(t, mgr, "tenant-1")
	ctx := tenantctx.WithTenant(context.Background(), "tenant-1")

	if valid, err := mgr.CheckClientCredentials(context.Background(), app.ClientID, app.ClientSecret); err == nil || valid {
		t.Errorf("no caller tenant: valid=%v err=%v, want an error", valid, err)
	}
	for name, pair := range map[string][2]string{"client_id": {"", "s"}, "client_secret": {app.ClientID, ""}} {
		valid, err := mgr.CheckClientCredentials(ctx, pair[0], pair[1])
		var qerr *dberrors.QBError
		if valid || !errors.As(err, &qerr) || qerr.Code != dberrors.ErrInvalidInput {
			t.Errorf("empty %s: valid=%v err=%v, want invalid input", name, valid, err)
		}
	}
}

func TestUpdateAppInTenant_EnabledIsStored(t *testing.T) {
	t.Parallel()
	for name, store := range clientCheckStores() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mgr := NewAppManager(store, nil)
			app := registerCheckApp(t, mgr, "tenant-1")
			if app.Disabled {
				t.Fatal("a new application must be enabled")
			}
			for _, enabled := range []bool{false, true} {
				if updated := setAppEnabled(t, mgr, app, enabled); updated.Disabled == enabled {
					t.Errorf("enabled=%v: update answered disabled=%v", enabled, updated.Disabled)
				}
				stored, err := store.GetApp(context.Background(), app.ClientID)
				if err != nil {
					t.Fatalf("GetApp: %v", err)
				}
				if stored.Disabled == enabled {
					t.Errorf("enabled=%v: stored disabled=%v", enabled, stored.Disabled)
				}
			}
			setAppEnabled(t, mgr, app, false)
			name := "renamed"
			updated, err := mgr.UpdateAppInTenant(context.Background(), "tenant-1", app.ClientID, UpdateAppOptions{Name: &name})
			if err != nil {
				t.Fatalf("UpdateAppInTenant: %v", err)
			}
			if !updated.Disabled {
				t.Error("an update that omits enabled must not enable the application")
			}
		})
	}
}

// TestDisabledClient_RefusedAtEveryOAuthEndpoint proves a disabled client is
// refused with the answer an unknown client gets, at the token endpoint, the
// mTLS token endpoint and the authorization endpoint.
func TestDisabledClient_RefusedAtEveryOAuthEndpoint(t *testing.T) {
	t.Parallel()
	for name, store := range clientCheckStores() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mgr := NewAppManager(store, nil)
			app := registerCheckApp(t, mgr, "tenant-1")
			p := &OIDCProvider{appStorage: store}
			ctx := context.Background()
			if err := p.AuthenticateClient(ctx, app.ClientID, app.ClientSecret); err != nil {
				t.Fatalf("an enabled client must authenticate: %v", err)
			}
			if _, err := p.validateAuthorizeClient(ctx, &AuthorizeRequest{ClientID: app.ClientID}); err != nil {
				t.Fatalf("an enabled client must be accepted at authorize: %v", err)
			}
			setAppEnabled(t, mgr, app, false)

			answers := func(clientID string) map[string]error {
				errs := clientAuthPaths(p, clientID, app.ClientSecret)
				_, errs["mtls"] = p.TokenMTLS(ctx, &MTLSTokenRequest{
					GrantType: GrantTypeClientCredentials, ClientID: clientID, CertThumbprintS256: "x",
				})
				return errs
			}
			disabled, unknown := answers(app.ClientID), answers("app_unknown")
			assertOAuthCodes(t, disabled, ErrOAuthInvalidClient)
			for path, err := range disabled {
				if err != nil && unknown[path] != nil && err.Error() != unknown[path].Error() {
					t.Errorf("%s: disabled answers %q, unknown answers %q", path, err, unknown[path])
				}
			}

			_, disabledErr := p.validateAuthorizeClient(ctx, &AuthorizeRequest{ClientID: app.ClientID})
			_, unknownErr := p.validateAuthorizeClient(ctx, &AuthorizeRequest{ClientID: "app_unknown"})
			if disabledErr == nil || unknownErr == nil || disabledErr.Error() != unknownErr.Error() {
				t.Errorf("authorize: disabled answers %v, unknown answers %v", disabledErr, unknownErr)
			}
		})
	}
}
