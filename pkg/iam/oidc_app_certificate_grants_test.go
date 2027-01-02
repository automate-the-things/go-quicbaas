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
	"slices"
	"testing"
)

const deviceCodeGrant = "urn:ietf:params:oauth:grant-type:device_code"

// certificateClientOptions registers a client of method with grants, and the
// certificate self_signed_tls_client_auth needs.
func certificateClientOptions(t *testing.T, method string, grants []string) RegisterAppOptions {
	t.Helper()
	opts := RegisterAppOptions{
		Name:                    "svc",
		GrantTypes:              grants,
		TokenEndpointAuthMethod: method,
	}
	if method == AuthMethodSelfSignedTLSClientAuth {
		opts.JWKS = jwksOf(t, validClientCert(t, "svc"))
	}
	return opts
}

func requireCertificateGrantRefused(t *testing.T, err error, grant string) {
	t.Helper()
	var metadata *AppMetadataError
	var refused *CertificateClientGrantError
	if !errors.As(err, &metadata) || !errors.As(err, &refused) || refused.GrantType != grant {
		t.Fatalf("err = %v, want the metadata refusal of the grant %s", err, grant)
	}
}

// A client of a certificate method registered without grant types gets
// client_credentials alone, with no response type and no redirect address;
// one registered with client_credentials keeps it; any other grant is refused
// as invalid metadata.
func TestRegisterApp_CertificateMethodGrants(t *testing.T) {
	t.Parallel()
	for _, method := range []string{AuthMethodTLSClientAuth, AuthMethodSelfSignedTLSClientAuth} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			mgr := NewAppManager(NewMemoryStorage(), nil)
			for _, grants := range [][]string{nil, {GrantTypeClientCredentials}} {
				app, err := mgr.RegisterApp(ctx, "tenant-1", certificateClientOptions(t, method, grants))
				if err != nil {
					t.Fatalf("RegisterApp(%v): %v", grants, err)
				}
				if !slices.Equal(app.GrantTypes, []string{GrantTypeClientCredentials}) || len(app.ResponseTypes) != 0 {
					t.Fatalf("RegisterApp(%v): grant types %v, response types %v; want client_credentials alone", grants, app.GrantTypes, app.ResponseTypes)
				}
			}
			for _, grant := range []string{GrantTypeAuthorizationCode, GrantTypeRefreshToken, deviceCodeGrant} {
				opts := certificateClientOptions(t, method, []string{GrantTypeClientCredentials, grant})
				opts.RedirectURIs = []string{"https://client.example/callback"}
				_, err := mgr.RegisterApp(ctx, "tenant-1", opts)
				requireCertificateGrantRefused(t, err, grant)
			}
		})
	}
}

// Clients of every secret method keep their default grants.
func TestRegisterApp_SecretMethodsKeepTheirGrantDefaults(t *testing.T) {
	t.Parallel()
	mgr := NewAppManager(NewMemoryStorage(), nil)
	for _, method := range []string{"", AuthMethodClientSecretBasic, AuthMethodClientSecretPost} {
		app, err := mgr.RegisterApp(context.Background(), "tenant-1", RegisterAppOptions{
			Name:                    "web",
			RedirectURIs:            []string{"https://client.example/callback"},
			TokenEndpointAuthMethod: method,
		})
		if err != nil {
			t.Fatalf("RegisterApp(%q): %v", method, err)
		}
		if !slices.Equal(app.GrantTypes, []string{GrantTypeAuthorizationCode, GrantTypeRefreshToken}) ||
			!slices.Equal(app.ResponseTypes, []string{ResponseTypeCode}) {
			t.Fatalf("RegisterApp(%q): grant types %v, response types %v", method, app.GrantTypes, app.ResponseTypes)
		}
	}
}

// An update that sets the method or the grant types is checked by the same
// rule on the resulting record; one that sets neither, such as a rename of a
// record an older build registered, is not.
func TestUpdateApp_CertificateMethodGrants(t *testing.T) {
	t.Parallel()
	for _, method := range []string{AuthMethodTLSClientAuth, AuthMethodSelfSignedTLSClientAuth} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			storage := NewMemoryStorage()
			mgr := NewAppManager(storage, nil)
			app, err := mgr.RegisterApp(ctx, "tenant-1", certificateClientOptions(t, method, nil))
			if err != nil {
				t.Fatalf("RegisterApp: %v", err)
			}

			cc := []string{GrantTypeClientCredentials}
			if _, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{GrantTypes: &cc}); err != nil {
				t.Fatalf("UpdateAppInTenant(client_credentials): %v", err)
			}
			for _, grant := range []string{GrantTypeAuthorizationCode, GrantTypeRefreshToken, deviceCodeGrant} {
				grants := []string{GrantTypeClientCredentials, grant}
				_, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{GrantTypes: &grants})
				requireCertificateGrantRefused(t, err, grant)
			}
			m := method
			_, err = mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{TokenEndpointAuthMethod: &m})
			if err != nil {
				t.Fatalf("UpdateAppInTenant(method) of a client_credentials client: %v", err)
			}

			// A record an older build registered with the defaults.
			stored, err := storage.GetApp(ctx, app.ClientID)
			if err != nil {
				t.Fatalf("GetApp: %v", err)
			}
			stored.GrantTypes = []string{GrantTypeAuthorizationCode, GrantTypeRefreshToken}
			if err := storage.UpdateApp(ctx, stored); err != nil {
				t.Fatalf("UpdateApp: %v", err)
			}
			name := "renamed"
			if _, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{Name: &name}); err != nil {
				t.Fatalf("rename of an older record: %v", err)
			}
			_, err = mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{TokenEndpointAuthMethod: &m})
			requireCertificateGrantRefused(t, err, GrantTypeAuthorizationCode)
		})
	}
}

// A secret client switched to a certificate method keeps only
// client_credentials; with any other grant the switch is refused.
func TestUpdateApp_SwitchToCertificateMethodChecksGrants(t *testing.T) {
	t.Parallel()
	ctx := grantorContext("app-admin")
	mgr := NewAppManager(NewMemoryStorage(), nil, withAppAdminGrants())
	app, err := mgr.RegisterApp(ctx, "tenant-1", RegisterAppOptions{Name: "web", RedirectURIs: []string{"https://client.example/callback"}})
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	method := AuthMethodTLSClientAuth
	_, err = mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{TokenEndpointAuthMethod: &method})
	requireCertificateGrantRefused(t, err, GrantTypeAuthorizationCode)

	cc := []string{GrantTypeClientCredentials}
	if _, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{TokenEndpointAuthMethod: &method, GrantTypes: &cc}); err != nil {
		t.Fatalf("switch with client_credentials: %v", err)
	}
}

// An update that switches a record to a certificate method and names no
// response types leaves none behind: such a client is granted
// client_credentials alone, so a response type it kept could never be used.
func TestUpdateApp_SwitchToCertificateMethodLeavesNoResponseTypes(t *testing.T) {
	t.Parallel()
	ctx := grantorContext("app-admin")
	mgr := NewAppManager(NewMemoryStorage(), nil, withAppAdminGrants())
	app, err := mgr.RegisterApp(ctx, "tenant-1", RegisterAppOptions{Name: "web", RedirectURIs: []string{"https://client.example/callback"}})
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	if len(app.ResponseTypes) == 0 {
		t.Fatal("the secret client was registered without a response type")
	}
	method := AuthMethodTLSClientAuth
	cc := []string{GrantTypeClientCredentials}
	updated, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{TokenEndpointAuthMethod: &method, GrantTypes: &cc})
	if err != nil {
		t.Fatalf("switch to %s: %v", method, err)
	}
	if len(updated.ResponseTypes) != 0 {
		t.Fatalf("response types after the switch = %v, want none", updated.ResponseTypes)
	}
	stored, err := mgr.GetAppInTenant(ctx, "tenant-1", app.ClientID)
	if err != nil {
		t.Fatalf("GetAppInTenant: %v", err)
	}
	if len(stored.ResponseTypes) != 0 {
		t.Fatalf("stored response types after the switch = %v, want none", stored.ResponseTypes)
	}
}

// UpdateRegisteredClient refuses, on the record the update replaces, the
// switch of a certificate client to a method that needs a secret, and writes
// nothing.
// The switch between the certificate methods stays possible, and an
// administrator's update (UpdateAppInTenant) may still switch.
func TestUpdateRegisteredClient_RefusesSecretMethodSwitch(t *testing.T) {
	t.Parallel()
	ctx := grantorContext("app-admin")
	mgr := NewAppManager(NewMemoryStorage(), nil, withAppAdminGrants())
	app, err := mgr.RegisterApp(ctx, "tenant-1", certificateClientOptions(t, AuthMethodTLSClientAuth, nil))
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	for _, method := range []string{AuthMethodClientSecretBasic, AuthMethodClientSecretPost} {
		m := method
		_, err := mgr.UpdateRegisteredClient(ctx, "tenant-1", app.ClientID, UpdateAppOptions{TokenEndpointAuthMethod: &m})
		var metadata *AppMetadataError
		var refused *CertificateClientSecretMethodError
		if !errors.As(err, &metadata) || !errors.As(err, &refused) || refused.From != AuthMethodTLSClientAuth || refused.To != method {
			t.Fatalf("switch to %s: err = %v, want the metadata refusal of the switch", method, err)
		}
		stored, err := mgr.GetAppInTenant(ctx, "tenant-1", app.ClientID)
		if err != nil {
			t.Fatalf("GetAppInTenant: %v", err)
		}
		if stored.TokenEndpointAuthMethod != AuthMethodTLSClientAuth {
			t.Fatalf("refused switch to %s wrote the method %s", method, stored.TokenEndpointAuthMethod)
		}
	}

	selfSigned := AuthMethodSelfSignedTLSClientAuth
	jwks := jwksOf(t, validClientCert(t, "svc"))
	if _, err := mgr.UpdateRegisteredClient(ctx, "tenant-1", app.ClientID, UpdateAppOptions{TokenEndpointAuthMethod: &selfSigned, JWKS: &jwks}); err != nil {
		t.Fatalf("switch between the certificate methods: %v", err)
	}

	basic := AuthMethodClientSecretBasic
	if _, err := mgr.UpdateAppInTenant(ctx, "tenant-1", app.ClientID, UpdateAppOptions{TokenEndpointAuthMethod: &basic}); err != nil {
		t.Fatalf("administrator's switch: %v", err)
	}
}
