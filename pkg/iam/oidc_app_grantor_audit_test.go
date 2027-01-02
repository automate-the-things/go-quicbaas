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
	"slices"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// appUpdateEntryPoints are the methods of AppManager that update an
// application of tenant-1, each as its own caller uses it.
var appUpdateEntryPoints = map[string]func(*AppManager, context.Context, string, UpdateAppOptions) (*Application, error){
	"UpdateApp": func(m *AppManager, ctx context.Context, clientID string, opts UpdateAppOptions) (*Application, error) {
		return m.UpdateApp(ctx, clientID, opts)
	},
	"UpdateAppInTenant": func(m *AppManager, ctx context.Context, clientID string, opts UpdateAppOptions) (*Application, error) {
		return m.UpdateAppInTenant(ctx, "tenant-1", clientID, opts)
	},
	"UpdateAppForRoute": func(m *AppManager, ctx context.Context, clientID string, opts UpdateAppOptions) (*Application, error) {
		return m.UpdateAppForRoute(ctx, "tenant-1", clientID, qrdbsdk.PermissionTenantsCreate, opts)
	},
	"UpdateAppEmbedded": func(m *AppManager, ctx context.Context, clientID string, opts UpdateAppOptions) (*Application, error) {
		return m.UpdateAppEmbedded(ctx, "tenant-1", clientID, opts)
	},
	"UpdateAppByClient": func(m *AppManager, ctx context.Context, clientID string, opts UpdateAppOptions) (*Application, error) {
		return m.UpdateAppByClient(ctx, "tenant-1", clientID, opts)
	},
}

// certificateClient registers a client with one certificate on a manager whose
// grantor gate lets the role reader grant x:read, and returns what the audit
// logger records from then on.
func certificateClient(t *testing.T) (*AppManager, *MemoryStorage, *recordingAuditLogger, *Application) {
	t.Helper()
	log := &recordingAuditLogger{}
	storage := NewMemoryStorage()
	mgr := NewAppManager(storage, nil,
		WithGrantorPermissions(&fakePermissionResolver{client: newGrantorRBAC()}),
		withAuthorizer(&policyAuthorizer{}),
		withDenyRules(NewDenyRuleSet(nil)),
		WithAppAuditLogger(log))
	app, err := mgr.RegisterApp(grantorContext("reader"), "tenant-1", selfSignedOptions(jwksOf(t, validClientCert(t, "old")), ""))
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	log.take()
	return mgr, storage, log, app
}

// A change of a client's certificates is recorded, attempt and result,
// whichever entry point carried it, also when it submits scopes too.
func TestClientCertificatesAudit_EveryUpdateEntryPoint(t *testing.T) {
	t.Parallel()
	scopes := []string{"x:read"}
	for name, update := range appUpdateEntryPoints {
		for with, submitted := range map[string]*[]string{"certificates": nil, "certificates and scopes": &scopes} {
			t.Run(name+"/"+with, func(t *testing.T) {
				t.Parallel()
				mgr, storage, log, app := certificateClient(t)
				jwks := jwksOf(t, validClientCert(t, "new"))
				if _, err := update(mgr, grantorContext("reader"), app.ClientID, UpdateAppOptions{JWKS: &jwks, Scopes: submitted}); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				event := requireResolvedCertificateRecords(t, log.take(), AuditOutcomeSuccess)
				if event.Action != auditActionClientCertificatesChanged {
					t.Fatalf("action = %q, want %q", event.Action, auditActionClientCertificatesChanged)
				}
				stored, err := storage.GetApp(context.Background(), app.ClientID)
				if err != nil || stored.JWKS != jwks {
					t.Fatalf("the new certificates were not stored: %v", err)
				}
			})
		}
	}
}

// An update whose scopes the caller may not grant changes no certificate and
// records no attempt, through every entry point that asks the grantor gate.
func TestClientCertificatesAudit_RefusedScopesRecordNothing(t *testing.T) {
	t.Parallel()
	for name, update := range appUpdateEntryPoints {
		if name == "UpdateAppEmbedded" {
			continue // Asks for a caller identity only.
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mgr, storage, log, app := certificateClient(t)
			jwks, scopes := jwksOf(t, validClientCert(t, "new")), []string{"x:write"}
			updated, err := update(mgr, grantorContext("reader"), app.ClientID, UpdateAppOptions{JWKS: &jwks, Scopes: &scopes})
			assertForbidden(t, err)
			if updated != nil {
				t.Fatal("a refused update returned an application")
			}
			if events := log.take(); len(events) != 0 {
				t.Fatalf("recorded %d events for a refused update, want none", len(events))
			}
			stored, err := storage.GetApp(context.Background(), app.ClientID)
			if err != nil || stored.JWKS == jwks || len(stored.Scopes) != 0 {
				t.Fatalf("a refused update landed: %v", err)
			}
		})
	}
}

// A rotation that loses its write to a grant of more scopes is decided again
// on the scopes the client then holds: the caller must be able to grant those.
func TestRotateSecretGrantorGate_ScopesGrantedMeanwhileCount(t *testing.T) {
	t.Parallel()
	for granted, refused := range map[string]bool{"x:write": true, "openid": false} {
		t.Run(granted, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			memory := NewMemoryStorage()
			other := NewAppManager(memory, nil)
			app, err := other.RegisterApp(ctx, "tenant-1", RegisterAppOptions{Name: "svc", GrantTypes: []string{GrantTypeClientCredentials}})
			if err != nil {
				t.Fatalf("RegisterApp: %v", err)
			}
			if _, err := other.GrantScopes(ctx, "tenant-1", app.ClientID, []string{"x:read"}); err != nil {
				t.Fatalf("GrantScopes: %v", err)
			}
			widened := []string{"x:read", granted}
			storage := &betweenReadAndWriteStorage{MemoryStorage: memory, between: func() {
				if _, err := other.GrantScopes(ctx, "tenant-1", app.ClientID, widened); err != nil {
					t.Errorf("GrantScopes between: %v", err)
				}
			}}
			mgr := NewAppManager(storage, nil,
				WithGrantorPermissions(&fakePermissionResolver{client: newGrantorRBAC()}),
				withAuthorizer(&policyAuthorizer{}),
				withDenyRules(NewDenyRuleSet(nil)))

			rotated, err := mgr.RotateSecretInTenant(grantorContext("reader"), "tenant-1", app.ClientID)
			if refused {
				assertRotationRefused(t, mgr, app, rotated, err)
				return
			}
			if err != nil {
				t.Fatalf("RotateSecretInTenant: %v", err)
			}
			if !slices.Equal(rotated.Scopes, widened) {
				t.Fatalf("Scopes = %v, want the scopes granted meanwhile, %v", rotated.Scopes, widened)
			}
		})
	}
}
