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
)

// interleavingStorage runs between after each application read, while hooks
// last, so another writer commits between an update's read and its write.
type interleavingStorage struct {
	*MemoryStorage
	between func()
	hooks   int
}

func (s *interleavingStorage) afterRead() {
	if s.hooks > 0 {
		s.hooks--
		s.between()
	}
}

func (s *interleavingStorage) GetApp(ctx context.Context, clientID string) (*Application, error) {
	app, err := s.MemoryStorage.GetApp(ctx, clientID)
	s.afterRead()
	return app, err
}

func (s *interleavingStorage) GetAppByTenant(ctx context.Context, tenantID, clientID string) (*Application, error) {
	app, err := s.MemoryStorage.GetAppByTenant(ctx, tenantID, clientID)
	s.afterRead()
	return app, err
}

// TestUpdateApp_RenameDuringRotationKeepsTheNewSet: a rename that read the
// application before a certificate rotation committed does not bring the
// retired set back; it is applied to the rotated record.
func TestUpdateApp_RenameDuringRotationKeepsTheNewSet(t *testing.T) {
	ctx := grantorContext("app-admin")
	retired, current := validClientCert(t, "retired"), validClientCert(t, "current")
	inner := NewMemoryStorage()
	app, err := NewAppManager(inner, nil).RegisterApp(ctx, "tenant-1", selfSignedOptions(jwksOf(t, retired), ""))
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	rotated := jwksOf(t, current)
	store := &interleavingStorage{MemoryStorage: inner, hooks: 1}
	store.between = func() {
		if _, err := NewAppManager(inner, nil, withAppAdminGrants()).UpdateApp(ctx, app.ClientID, UpdateAppOptions{JWKS: &rotated}); err != nil {
			t.Fatalf("rotation: %v", err)
		}
	}

	name := "renamed"
	if _, err := NewAppManager(store, nil).UpdateApp(ctx, app.ClientID, UpdateAppOptions{Name: &name}); err != nil {
		t.Fatalf("rename: %v", err)
	}

	got, err := inner.GetApp(ctx, app.ClientID)
	if err != nil {
		t.Fatalf("GetApp: %v", err)
	}
	if got.JWKS != rotated {
		t.Fatal("the rename wrote back the JWK Set it read before the rotation")
	}
	if got.Name != name {
		t.Fatalf("name = %q, want %q", got.Name, name)
	}
}

// TestUpdateApp_ConflictAfterBoundedTries: an update that loses its write on
// every try stops with AppUpdateConflictError and writes nothing.
func TestUpdateApp_ConflictAfterBoundedTries(t *testing.T) {
	ctx := context.Background()
	inner := NewMemoryStorage()
	app, err := NewAppManager(inner, nil).RegisterApp(ctx, "tenant-1", RegisterAppOptions{
		Name: "svc", GrantTypes: []string{GrantTypeClientCredentials},
	})
	if err != nil {
		t.Fatalf("RegisterApp: %v", err)
	}
	store := &interleavingStorage{MemoryStorage: inner, hooks: 1 << 10}
	other := 0
	store.between = func() {
		other++
		prefix := "other-" + string(rune('a'+other%26))
		if _, err := NewAppManager(inner, nil).UpdateApp(ctx, app.ClientID, UpdateAppOptions{ResourcePrefix: &prefix}); err != nil {
			t.Fatalf("other writer: %v", err)
		}
	}

	name := "renamed"
	_, err = NewAppManager(store, nil).UpdateApp(ctx, app.ClientID, UpdateAppOptions{Name: &name})
	var conflict *AppUpdateConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("UpdateApp error = %v, want *AppUpdateConflictError", err)
	}
	var coded *dberrors.QBError
	if !errors.As(err, &coded) || coded.Code != dberrors.ErrConflict {
		t.Fatalf("UpdateApp error = %v, want a conflict code", err)
	}
	got, err := inner.GetApp(ctx, app.ClientID)
	if err != nil {
		t.Fatalf("GetApp: %v", err)
	}
	if got.Name == name {
		t.Fatal("a conflicting update wrote the name")
	}
}
