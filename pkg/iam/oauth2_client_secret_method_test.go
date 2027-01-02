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
	"testing"
)

// secretMethodStores names each AppStorage the secret check runs in.
func secretMethodStores() map[string]func() AppStorage {
	return map[string]func() AppStorage{
		"memory":  func() AppStorage { return NewMemoryStorage() },
		"backend": func() AppStorage { return NewBackendStorage(newMockKVStore91()) },
	}
}

// TestClientSecret_RefusedOnceSwitchedToCertificate: a client issued a secret
// and then switched to self_signed_tls_client_auth is refused that secret on
// every grant that takes one, and by the client authentication of
// introspection and revocation.
func TestClientSecret_RefusedOnceSwitchedToCertificate(t *testing.T) {
	for name, newStore := range secretMethodStores() {
		t.Run(name, func(t *testing.T) {
			ctx := grantorContext("app-admin")
			store := newStore()
			mgr := NewAppManager(store, nil, withAppAdminGrants())
			app, err := mgr.RegisterApp(ctx, "tenant-1", RegisterAppOptions{
				Name:       "svc",
				GrantTypes: []string{GrantTypeClientCredentials},
			})
			if err != nil {
				t.Fatalf("RegisterApp: %v", err)
			}
			if ok, err := store.ValidateClientSecret(ctx, app.ClientID, app.ClientSecret); err != nil || !ok {
				t.Fatalf("secret client: ValidateClientSecret = %v, %v; want true", ok, err)
			}

			method := AuthMethodSelfSignedTLSClientAuth
			jwks := jwksOf(t, validClientCert(t, "svc"))
			if _, err := mgr.UpdateApp(ctx, app.ClientID, UpdateAppOptions{
				TokenEndpointAuthMethod: &method,
				JWKS:                    &jwks,
			}); err != nil {
				t.Fatalf("UpdateApp: %v", err)
			}

			if ok, err := store.ValidateClientSecret(ctx, app.ClientID, app.ClientSecret); ok {
				t.Fatalf("certificate client: ValidateClientSecret = true, %v; want false", err)
			}
			if _, err := mgr.ValidateClient(ctx, app.ClientID, app.ClientSecret); err == nil {
				t.Fatal("certificate client: ValidateClient accepted the secret")
			}
			p := &OIDCProvider{appStorage: store}
			assertOAuthCodes(t, clientAuthPaths(p, app.ClientID, app.ClientSecret), ErrOAuthInvalidClient)
		})
	}
}

// TestClientSecret_NotIssuedToCertificateClient: registration of a client that
// authenticates with a certificate returns no secret.
func TestClientSecret_NotIssuedToCertificateClient(t *testing.T) {
	_, _, app := registerSelfSigned(t, jwksOf(t, validClientCert(t, "svc")), "")
	if app.ClientSecret != "" {
		t.Fatalf("self_signed_tls_client_auth registration returned a client secret")
	}
}

// TestClientSecret_RecordWithoutMethodKeepsWorking: a record written before the
// method was recorded authenticates with its secret as before.
func TestClientSecret_RecordWithoutMethodKeepsWorking(t *testing.T) {
	for name, newStore := range secretMethodStores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			store := newStore()
			secret, digest, err := generateClientSecret()
			if err != nil {
				t.Fatalf("generateClientSecret: %v", err)
			}
			if err := store.CreateApp(ctx, &Application{
				ClientID: "app_tenant-1_old", TenantID: "tenant-1", Name: "old", ClientSecret: digest,
			}); err != nil {
				t.Fatalf("CreateApp: %v", err)
			}
			if ok, err := store.ValidateClientSecret(ctx, "app_tenant-1_old", secret); err != nil || !ok {
				t.Fatalf("ValidateClientSecret = %v, %v; want true", ok, err)
			}
		})
	}
}
