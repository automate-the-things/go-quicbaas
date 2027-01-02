package iam

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"
)

// newCredentialGateApp registers an app in tenant-1 and grants it x:read and
// x:write through an x-admin caller, so a reader holds less than the client.
func newCredentialGateApp(t *testing.T) (*AppManager, *Application) {
	t.Helper()
	mgr, _, app := newGrantorTestApp(t, &fakePermissionResolver{client: newGrantorRBAC()})
	scopes := []string{"x:read", "x:write"}
	if _, err := mgr.UpdateAppInTenant(grantorContext("x-admin"), "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &scopes}); err != nil {
		t.Fatalf("grant scopes: %v", err)
	}
	return mgr, app
}

func testThumbprint(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// assertCredentialUnchanged fails unless the stored app keeps its auth
// method and pin.
func assertCredentialUnchanged(t *testing.T, mgr *AppManager, clientID, method, pin string) {
	t.Helper()
	got, err := mgr.GetAppInTenant(context.Background(), "tenant-1", clientID)
	if err != nil {
		t.Fatalf("GetAppInTenant: %v", err)
	}
	if got.TokenEndpointAuthMethod != method || got.MTLSCertThumbprint != pin {
		t.Fatalf("credential = (%q, %q), want (%q, %q): a refused update must not land",
			got.TokenEndpointAuthMethod, got.MTLSCertThumbprint, method, pin)
	}
}

func TestUpdateAppGrantorGate_CredentialChangeChecksStoredScopes(t *testing.T) {
	t.Parallel()

	t.Run("auth method change by a caller below the client's scopes is refused", func(t *testing.T) {
		t.Parallel()
		mgr, app := newCredentialGateApp(t)
		before, err := mgr.GetAppInTenant(context.Background(), "tenant-1", app.ClientID)
		if err != nil {
			t.Fatal(err)
		}
		method := AuthMethodTLSClientAuth
		if method == before.TokenEndpointAuthMethod {
			method = AuthMethodClientSecretPost
		}
		_, err = mgr.UpdateAppInTenant(grantorContext("reader"), "tenant-1", app.ClientID,
			UpdateAppOptions{TokenEndpointAuthMethod: &method})
		var notGrantable *ScopeNotGrantableError
		if !errors.As(err, &notGrantable) || notGrantable.Scope != "x:write" {
			t.Fatalf("err = %v, want *ScopeNotGrantableError for x:write", err)
		}
		assertForbidden(t, err)
		assertCredentialUnchanged(t, mgr, app.ClientID, before.TokenEndpointAuthMethod, before.MTLSCertThumbprint)
	})

	t.Run("certificate pin change by a caller below the client's scopes is refused", func(t *testing.T) {
		t.Parallel()
		mgr, app := newCredentialGateApp(t)
		before, err := mgr.GetAppInTenant(context.Background(), "tenant-1", app.ClientID)
		if err != nil {
			t.Fatal(err)
		}
		method := AuthMethodSelfSignedTLSClientAuth
		pin := testThumbprint("attacker")
		_, err = mgr.UpdateAppInTenant(grantorContext("reader"), "tenant-1", app.ClientID,
			UpdateAppOptions{TokenEndpointAuthMethod: &method, MTLSCertThumbprint: &pin})
		var notGrantable *ScopeNotGrantableError
		if !errors.As(err, &notGrantable) {
			t.Fatalf("err = %v, want *ScopeNotGrantableError", err)
		}
		assertCredentialUnchanged(t, mgr, app.ClientID, before.TokenEndpointAuthMethod, before.MTLSCertThumbprint)

		pinOnly := testThumbprint("attacker-2")
		_, err = mgr.UpdateAppInTenant(grantorContext("reader"), "tenant-1", app.ClientID,
			UpdateAppOptions{MTLSCertThumbprint: &pinOnly})
		if !errors.As(err, &notGrantable) {
			t.Fatalf("pin-only change: err = %v, want *ScopeNotGrantableError", err)
		}
		assertCredentialUnchanged(t, mgr, app.ClientID, before.TokenEndpointAuthMethod, before.MTLSCertThumbprint)
	})

	t.Run("a caller covering the scopes without the credential grant is refused", func(t *testing.T) {
		t.Parallel()
		for _, scoped := range []bool{true, false} {
			mgr, app := newCredentialGateApp(t)
			if !scoped {
				none := []string{}
				if _, err := mgr.UpdateAppInTenant(grantorContext("x-admin"), "tenant-1", app.ClientID, UpdateAppOptions{Scopes: &none}); err != nil {
					t.Fatalf("clear scopes: %v", err)
				}
			}
			before, err := mgr.GetAppInTenant(context.Background(), "tenant-1", app.ClientID)
			if err != nil {
				t.Fatal(err)
			}
			method := AuthMethodSelfSignedTLSClientAuth
			pin := testThumbprint("app-editor")
			_, err = mgr.UpdateAppInTenant(grantorContext("x-admin"), "tenant-1", app.ClientID,
				UpdateAppOptions{TokenEndpointAuthMethod: &method, MTLSCertThumbprint: &pin})
			var refused *AppCredentialGrantError
			if !errors.As(err, &refused) || refused.Permission != "tenants:create" || refused.ClientID != app.ClientID {
				t.Fatalf("scoped %v: err = %v, want *AppCredentialGrantError for tenants:create", scoped, err)
			}
			assertForbidden(t, err)
			assertCredentialUnchanged(t, mgr, app.ClientID, before.TokenEndpointAuthMethod, before.MTLSCertThumbprint)
		}
	})

	t.Run("each credential field takes the credential grant", func(t *testing.T) {
		t.Parallel()
		method, pin := AuthMethodTLSClientAuth, testThumbprint("replacement")
		jwks, jwksURI := jwksOf(t, validClientCert(t, "client")), "https://client.example/jwks.json"
		for field, opts := range map[string]UpdateAppOptions{
			"token_endpoint_auth_method": {TokenEndpointAuthMethod: &method},
			"mtls_cert_thumbprint":       {MTLSCertThumbprint: &pin},
			"jwks":                       {JWKS: &jwks},
			"jwks_uri":                   {JWKSURI: &jwksURI},
		} {
			mgr, app := newCredentialGateApp(t)
			selfSigned, registered := AuthMethodSelfSignedTLSClientAuth, testThumbprint("registered")
			if _, err := mgr.UpdateAppEmbedded(grantorContext(), "tenant-1", app.ClientID,
				UpdateAppOptions{TokenEndpointAuthMethod: &selfSigned, MTLSCertThumbprint: &registered}); err != nil {
				t.Fatalf("%s: UpdateAppEmbedded: %v", field, err)
			}
			_, err := mgr.UpdateAppInTenant(grantorContext("x-admin", "secret-rotator"), "tenant-1", app.ClientID, opts)
			var refused *AppCredentialGrantError
			if !errors.As(err, &refused) || refused.Permission != "tenants:create" {
				t.Fatalf("%s: err = %v, want *AppCredentialGrantError for tenants:create", field, err)
			}
			got, err := mgr.GetAppInTenant(context.Background(), "tenant-1", app.ClientID)
			if err != nil {
				t.Fatal(err)
			}
			if changesCredential(got, UpdateAppOptions{TokenEndpointAuthMethod: &selfSigned, MTLSCertThumbprint: &registered}) ||
				got.JWKS != "" || got.JWKSURI != "" {
				t.Fatalf("%s: a refused update must not land: %+v", field, got)
			}
			if _, err := mgr.UpdateAppInTenant(grantorContext("x-admin", "credential-admin"), "tenant-1", app.ClientID, opts); err != nil {
				t.Fatalf("%s: with the grant: %v", field, err)
			}
			got, err = mgr.GetAppInTenant(context.Background(), "tenant-1", app.ClientID)
			if err != nil {
				t.Fatal(err)
			}
			if changesCredential(got, opts) {
				t.Fatalf("%s: the allowed update did not land: %+v", field, got)
			}
		}
	})

	t.Run("a client managing its own registration needs its scopes only", func(t *testing.T) {
		t.Parallel()
		mgr, app := newCredentialGateApp(t)
		method := AuthMethodSelfSignedTLSClientAuth
		pin := testThumbprint("client")
		opts := UpdateAppOptions{TokenEndpointAuthMethod: &method, MTLSCertThumbprint: &pin}
		var notGrantable *ScopeNotGrantableError
		if _, err := mgr.UpdateRegisteredClient(grantorContext("reader"), "tenant-1", app.ClientID, opts); !errors.As(err, &notGrantable) {
			t.Fatalf("below the scopes: err = %v, want *ScopeNotGrantableError", err)
		}
		if _, err := mgr.UpdateRegisteredClient(grantorContext("x-admin"), "tenant-1", app.ClientID, opts); err != nil {
			t.Fatalf("UpdateRegisteredClient: %v", err)
		}
		assertCredentialUnchanged(t, mgr, app.ClientID, method, pin)
	})

	t.Run("an embedded caller needs an identity and no permission", func(t *testing.T) {
		t.Parallel()
		mgr, app := newCredentialGateApp(t)
		before, err := mgr.GetAppInTenant(context.Background(), "tenant-1", app.ClientID)
		if err != nil {
			t.Fatal(err)
		}
		method := AuthMethodSelfSignedTLSClientAuth
		pin := testThumbprint("embedded")
		opts := UpdateAppOptions{TokenEndpointAuthMethod: &method, MTLSCertThumbprint: &pin}
		var unresolved *GrantorUnresolvedError
		if _, err := mgr.UpdateAppEmbedded(context.Background(), "tenant-1", app.ClientID, opts); !errors.As(err, &unresolved) {
			t.Fatalf("no identity: err = %v, want *GrantorUnresolvedError", err)
		}
		assertCredentialUnchanged(t, mgr, app.ClientID, before.TokenEndpointAuthMethod, before.MTLSCertThumbprint)
		if _, err := mgr.UpdateAppEmbedded(grantorContext(), "tenant-1", app.ClientID, opts); err != nil {
			t.Fatalf("UpdateAppEmbedded: %v", err)
		}
		assertCredentialUnchanged(t, mgr, app.ClientID, method, pin)
	})

	t.Run("a caller covering the client's scopes changes the credential", func(t *testing.T) {
		t.Parallel()
		mgr, app := newCredentialGateApp(t)
		method := AuthMethodSelfSignedTLSClientAuth
		pin := testThumbprint("owner")
		if _, err := mgr.UpdateAppInTenant(grantorContext("x-admin", "credential-admin"), "tenant-1", app.ClientID,
			UpdateAppOptions{TokenEndpointAuthMethod: &method, MTLSCertThumbprint: &pin}); err != nil {
			t.Fatalf("UpdateAppInTenant: %v", err)
		}
		assertCredentialUnchanged(t, mgr, app.ClientID, method, pin)
	})

	t.Run("resubmitting the stored credential is no change and is not gated", func(t *testing.T) {
		t.Parallel()
		mgr, app := newCredentialGateApp(t)
		before, err := mgr.GetAppInTenant(context.Background(), "tenant-1", app.ClientID)
		if err != nil {
			t.Fatal(err)
		}
		name := "renamed"
		method := before.TokenEndpointAuthMethod
		pin := before.MTLSCertThumbprint
		if _, err := mgr.UpdateAppInTenant(grantorContext("reader"), "tenant-1", app.ClientID,
			UpdateAppOptions{Name: &name, TokenEndpointAuthMethod: &method, MTLSCertThumbprint: &pin}); err != nil {
			t.Fatalf("UpdateAppInTenant: %v", err)
		}
		assertAppUnchanged(t, mgr, app.ClientID, "renamed", []string{"x:read", "x:write"})
	})
}

// assertSecretValidates fails unless the client's secret validates (want true)
// or is refused (want false).
func assertSecretValidates(t *testing.T, mgr *AppManager, clientID, secret string, want bool) {
	t.Helper()
	ok, err := mgr.ValidateClientCredentials(context.Background(), clientID, secret)
	if want && (err != nil || !ok) {
		t.Fatalf("ValidateClientCredentials = (%v, %v), want the secret to validate", ok, err)
	}
	if !want && ok {
		t.Fatal("ValidateClientCredentials accepted a secret that must no longer validate")
	}
}

// A rotation hands the caller the client's new secret, and with it the
// client's authority, so it runs the grantor gate over the stored scopes.
func TestRotateSecretGrantorGate_ChecksStoredScopes(t *testing.T) {
	t.Parallel()

	t.Run("a caller below the client's scopes is refused and the old secret stays", func(t *testing.T) {
		t.Parallel()
		mgr, app := newCredentialGateApp(t)
		if app.ClientSecret == "" {
			t.Fatal("registration returned no client secret")
		}
		rotated, err := mgr.RotateSecretInTenant(grantorContext("reader"), "tenant-1", app.ClientID)
		var notGrantable *ScopeNotGrantableError
		if !errors.As(err, &notGrantable) || notGrantable.Scope != "x:write" {
			t.Fatalf("err = %v, want *ScopeNotGrantableError for x:write", err)
		}
		assertForbidden(t, err)
		if rotated != nil {
			t.Fatalf("a refused rotation returned an application: %+v", rotated)
		}
		assertSecretValidates(t, mgr, app.ClientID, app.ClientSecret, true)
	})

	t.Run("an embedded caller needs an identity and no permission", func(t *testing.T) {
		t.Parallel()
		mgr, app := newCredentialGateApp(t)
		var unresolved *GrantorUnresolvedError
		if _, err := mgr.RotateSecretEmbedded(context.Background(), "tenant-1", app.ClientID); !errors.As(err, &unresolved) {
			t.Fatalf("no identity: err = %v, want *GrantorUnresolvedError", err)
		}
		assertSecretValidates(t, mgr, app.ClientID, app.ClientSecret, true)
		rotated, err := mgr.RotateSecretEmbedded(grantorContext("reader"), "tenant-1", app.ClientID)
		if err != nil {
			t.Fatalf("RotateSecretEmbedded: %v", err)
		}
		assertSecretValidates(t, mgr, app.ClientID, rotated.ClientSecret, true)
		assertSecretValidates(t, mgr, app.ClientID, app.ClientSecret, false)
	})

	t.Run("a caller covering the client's scopes rotates the secret", func(t *testing.T) {
		t.Parallel()
		mgr, app := newCredentialGateApp(t)
		rotated, err := mgr.RotateSecretInTenant(grantorContext("x-admin"), "tenant-1", app.ClientID)
		if err != nil {
			t.Fatalf("RotateSecretInTenant: %v", err)
		}
		if rotated.ClientSecret == "" || rotated.ClientSecret == app.ClientSecret {
			t.Fatalf("rotated secret = %q, want a new, different secret", rotated.ClientSecret)
		}
		assertSecretValidates(t, mgr, app.ClientID, rotated.ClientSecret, true)
		assertSecretValidates(t, mgr, app.ClientID, app.ClientSecret, false)
	})
}
