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

// Package appcredstest is the one scenario every SDK transport's test runs to
// prove that checking an application's client ID and secret answers the same
// on each of them.
package appcredstest

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

const (
	// Tenant is the tenant the server must bind the caller to.
	Tenant = "acme"
	// OtherTenant owns the client the caller must learn nothing about.
	OtherTenant = "globex"
)

// Fixture is a real AppManager with one client in each tenant.
type Fixture struct {
	Apps          *iam.AppManager
	mine, foreign *iam.Application
	storage       *switchableStorage
}

// switchableStorage is an application store that can be made to fail its
// reads, as a store outage does.
type switchableStorage struct {
	*iam.MemoryStorage
	down atomic.Bool
}

func (s *switchableStorage) outage() error {
	if s.down.Load() {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "appcredstest.outage"}
	}
	return nil
}

func (s *switchableStorage) GetAppByTenant(ctx context.Context, tenantID, clientID string) (*iam.Application, error) {
	if err := s.outage(); err != nil {
		return nil, err
	}
	return s.MemoryStorage.GetAppByTenant(ctx, tenantID, clientID)
}

func (s *switchableStorage) ValidateClientSecret(ctx context.Context, clientID, clientSecret string) (bool, error) {
	if err := s.outage(); err != nil {
		return false, err
	}
	return s.MemoryStorage.ValidateClientSecret(ctx, clientID, clientSecret)
}

// New returns the fixture a transport's test server is built over.
func New(t *testing.T) *Fixture {
	t.Helper()
	storage := &switchableStorage{MemoryStorage: iam.NewMemoryStorage()}
	apps := iam.NewAppManager(storage, nil)
	register := func(tenantID string) *iam.Application {
		app, err := apps.RegisterApp(context.Background(), tenantID, iam.RegisterAppOptions{
			Name: "app of " + tenantID, RedirectURIs: []string{"https://app.example/callback"},
		})
		if err != nil {
			t.Fatalf("RegisterApp in %s: %v", tenantID, err)
		}
		return app
	}
	return &Fixture{Apps: apps, mine: register(Tenant), foreign: register(OtherTenant), storage: storage}
}

// ClientID is the caller's own client.
func (f *Fixture) ClientID() string { return f.mine.ClientID }

// ClientSecret is the secret the caller's own client was registered with.
func (f *Fixture) ClientSecret() string { return f.mine.ClientSecret }

// Check drives client, whose calls reach the server as a caller of Tenant,
// through a rotation, every pair that must be answered "not valid", a named
// foreign tenant and a store outage.
func (f *Fixture) Check(ctx context.Context, t *testing.T, client iamsdk.AppClient) {
	t.Helper()

	valid, err := client.ValidateCredentials(ctx, Tenant, f.mine.ClientID, f.mine.ClientSecret)
	if err != nil || !valid {
		t.Fatalf("the registered secret: got %v, %v, want true, nil", valid, err)
	}

	rotated, err := client.RotateSecret(ctx, Tenant, f.mine.ClientID)
	if err != nil {
		t.Fatalf("RotateSecret: %v", err)
	}
	if rotated.ClientSecret == "" || rotated.ClientSecret == f.mine.ClientSecret {
		t.Fatal("RotateSecret returned no new secret")
	}

	for _, tt := range []struct {
		name, clientID, secret string
		want                   bool
	}{
		{"new secret after rotation", f.mine.ClientID, rotated.ClientSecret, true},
		{"old secret after rotation", f.mine.ClientID, f.mine.ClientSecret, false},
		{"wrong secret", f.mine.ClientID, "sk_guess", false},
		{"unknown client", "app_acme_absent", rotated.ClientSecret, false},
		{"client of another tenant", f.foreign.ClientID, f.foreign.ClientSecret, false},
	} {
		valid, err := client.ValidateCredentials(ctx, Tenant, tt.clientID, tt.secret)
		if err != nil || valid != tt.want {
			t.Errorf("%s: got %v, %v, want %v, nil", tt.name, valid, err, tt.want)
		}
	}

	f.wantError(ctx, t, client, "naming another tenant", OtherTenant, f.foreign.ClientID, f.foreign.ClientSecret)

	f.storage.down.Store(true)
	defer f.storage.down.Store(false)
	f.wantError(ctx, t, client, "store outage", Tenant, f.mine.ClientID, rotated.ClientSecret)
}

func (f *Fixture) wantError(ctx context.Context, t *testing.T, client iamsdk.AppClient, name, tenantID, clientID, secret string) {
	t.Helper()
	valid, err := client.ValidateCredentials(ctx, tenantID, clientID, secret)
	if err == nil || valid {
		t.Errorf("%s: got %v, %v, want an error and never a verdict", name, valid, err)
		return
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("%s: the error text repeats the client secret", name)
	}
}
