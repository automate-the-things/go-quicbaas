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
	"sync"
	"testing"
)

// betweenReadAndWriteStorage runs between once, right after the first read of
// an application, so another writer's change lands between a writer's read
// and its write.
type betweenReadAndWriteStorage struct {
	*MemoryStorage
	once    sync.Once
	between func()
}

func (s *betweenReadAndWriteStorage) GetApp(ctx context.Context, clientID string) (*Application, error) {
	app, err := s.MemoryStorage.GetApp(ctx, clientID)
	s.once.Do(s.between)
	return app, err
}

func (s *betweenReadAndWriteStorage) GetAppByTenant(ctx context.Context, tenantID, clientID string) (*Application, error) {
	app, err := s.MemoryStorage.GetAppByTenant(ctx, tenantID, clientID)
	s.once.Do(s.between)
	return app, err
}

// TestAppWriters_KeepACertificateChangeBetweenReadAndWrite proves that each
// writer of an application record keeps a change of the client's
// certificates committed between its read and its write, and still makes its
// own change.
func TestAppWriters_KeepACertificateChangeBetweenReadAndWrite(t *testing.T) {
	t.Parallel()
	writers := map[string]func(t *testing.T, m *AppManager, clientID string) func(t *testing.T, stored, before *Application){
		"RotateSecretInTenant": func(t *testing.T, m *AppManager, clientID string) func(*testing.T, *Application, *Application) {
			if _, err := m.RotateSecretInTenant(context.Background(), "tenant-1", clientID); err != nil {
				t.Fatalf("RotateSecretInTenant: %v", err)
			}
			return func(t *testing.T, stored, before *Application) {
				if stored.ClientSecret == before.ClientSecret {
					t.Fatal("the secret was not rotated")
				}
			}
		},
		"GrantScopes": func(t *testing.T, m *AppManager, clientID string) func(*testing.T, *Application, *Application) {
			if _, err := m.GrantScopes(context.Background(), "tenant-1", clientID, []string{"granted"}); err != nil {
				t.Fatalf("GrantScopes: %v", err)
			}
			return func(t *testing.T, stored, _ *Application) {
				if !slices.Equal(stored.Scopes, []string{"granted"}) {
					t.Fatalf("scopes = %v, want [granted]", stored.Scopes)
				}
			}
		},
		"rotateAgentCredential": func(t *testing.T, m *AppManager, clientID string) func(*testing.T, *Application, *Application) {
			var seen []*Application
			if _, err := m.rotateAgentCredential(context.Background(), "tenant-1", clientID, []string{"agent"}, func(app *Application) {
				seen = append(seen, app)
			}); err != nil {
				t.Fatalf("rotateAgentCredential: %v", err)
			}
			return func(t *testing.T, stored, before *Application) {
				if stored.ClientSecret == before.ClientSecret || !slices.Equal(stored.Scopes, []string{"agent"}) {
					t.Fatalf("secret rotated = %v, scopes = %v", stored.ClientSecret != before.ClientSecret, stored.Scopes)
				}
				// beforeWrite saw the record of every try, the last one
				// being what was stored.
				if len(seen) != 2 || seen[1].JWKS != stored.JWKS {
					t.Fatalf("beforeWrite ran %d times; want 2, the last with the stored certificates", len(seen))
				}
			}
		},
	}
	for name, write := range writers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			oldCert, newCert := validClientCert(t, "old"), validClientCert(t, "new")
			rotated := jwksOf(t, newCert)
			storage := &betweenReadAndWriteStorage{MemoryStorage: NewMemoryStorage()}
			mgr := NewAppManager(storage, nil)
			app, err := mgr.RegisterApp(ctx, "tenant-1", selfSignedOptions(jwksOf(t, oldCert), ""))
			if err != nil {
				t.Fatalf("RegisterApp: %v", err)
			}
			before, err := storage.MemoryStorage.GetApp(ctx, app.ClientID)
			if err != nil {
				t.Fatalf("GetApp: %v", err)
			}
			storage.between = func() {
				current, err := storage.MemoryStorage.GetApp(ctx, app.ClientID)
				if err != nil {
					t.Errorf("GetApp between: %v", err)
					return
				}
				current.JWKS = rotated
				if err := storage.MemoryStorage.UpdateApp(ctx, current); err != nil {
					t.Errorf("certificate change between: %v", err)
				}
			}

			check := write(t, mgr, app.ClientID)
			stored, err := storage.MemoryStorage.GetApp(ctx, app.ClientID)
			if err != nil {
				t.Fatalf("GetApp: %v", err)
			}
			if stored.JWKS != rotated {
				t.Fatal("the writer brought the old certificates back")
			}
			check(t, stored, before)
		})
	}
}
