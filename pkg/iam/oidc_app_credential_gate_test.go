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

	t.Run("a caller covering the client's scopes changes the credential", func(t *testing.T) {
		t.Parallel()
		mgr, app := newCredentialGateApp(t)
		method := AuthMethodSelfSignedTLSClientAuth
		pin := testThumbprint("owner")
		if _, err := mgr.UpdateAppInTenant(grantorContext("x-admin"), "tenant-1", app.ClientID,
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
