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

package statebackend

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

// migrationFixture is a handler with one tenant's legacy state, an
// unrelated object with the old prefix, and an object of another tenant.
func migrationFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, 0)
	f.objects.data["t1|tfstate:prod"] = []byte(`{"serial":7}`)
	f.objects.data["t1|tfstate:notes"] = []byte("ordinary object")
	f.objects.data["t2|tfstate:prod"] = []byte(`{"serial":1}`)
	return f
}

func migrate(f *fixture, names ...string) ([]string, error) {
	return migrateLegacyStates(context.Background(), f.objects, newLocker(f.locks), "t1", names)
}

// TestMigrateLegacyStates_MovesOnlyTheNamedStates: a state the earlier
// handler wrote reads through the handler after its move; an object with
// the old prefix that is not named, and another tenant's state, stay as
// they were.
func TestMigrateLegacyStates_MovesOnlyTheNamedStates(t *testing.T) {
	f := migrationFixture(t)
	wantStatus(t, f.do(t, "t1", http.MethodGet, "prod", "", nil), http.StatusNotFound, "GET before the move")

	moved, err := migrate(f, "prod", "absent")
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(moved) != 1 || moved[0] != "prod" {
		t.Fatalf("moved %v, want [prod]", moved)
	}
	rec := f.do(t, "t1", http.MethodGet, "prod", "", nil)
	wantStatus(t, rec, http.StatusOK, "GET after the move")
	if got := rec.Body.String(); got != `{"serial":7}` {
		t.Fatalf("migrated state reads %q", got)
	}
	if _, ok := f.objects.data["t1|tfstate:prod"]; ok {
		t.Fatal("the legacy copy of the moved state is still stored")
	}
	if got := string(f.objects.data["t1|tfstate:notes"]); got != "ordinary object" {
		t.Fatalf("an unnamed object with the old prefix became %q", got)
	}
	if got := string(f.objects.data["t2|tfstate:prod"]); got != `{"serial":1}` {
		t.Fatalf("another tenant's legacy state became %q", got)
	}
	if _, ok := f.objects.data["t2|"+objectKey("prod")]; ok {
		t.Fatal("another tenant's state was moved")
	}
	if _, ok := f.objects.data["t1|"+objectKey("absent")]; ok {
		t.Fatal("a name with no legacy object produced a state")
	}
}

// TestMigrateLegacyStates_RefusedWhileLocked: an apply holding the lock
// keeps the move from running, and nothing is copied or deleted.
func TestMigrateLegacyStates_RefusedWhileLocked(t *testing.T) {
	f := migrationFixture(t)
	wantStatus(t, f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "apply-1"})), http.StatusOK, "LOCK")

	_, err := migrate(f, "prod")
	var locked *lockedError
	if !errors.As(err, &locked) || locked.Holder.ID != "apply-1" {
		t.Fatalf("migrate under a held lock: %v, want the holder apply-1", err)
	}
	if _, ok := f.objects.data["t1|"+objectKey("prod")]; ok {
		t.Fatal("a state was written while an apply held the lock")
	}
	if _, ok := f.objects.data["t1|tfstate:prod"]; !ok {
		t.Fatal("the legacy state was deleted while an apply held the lock")
	}
}

// TestMigrateLegacyStates_KeepsAnExistingReservedState: a reserved state
// with other bytes is not overwritten and its legacy copy is kept.
func TestMigrateLegacyStates_KeepsAnExistingReservedState(t *testing.T) {
	f := migrationFixture(t)
	f.objects.data["t1|"+objectKey("prod")] = []byte(`{"serial":9}`)

	if _, err := migrate(f, "prod"); !errors.Is(err, errStateExists) {
		t.Fatalf("migrate over an existing state: %v, want errStateExists", err)
	}
	if got := string(f.objects.data["t1|"+objectKey("prod")]); got != `{"serial":9}` {
		t.Fatalf("the existing state became %q", got)
	}
	if _, ok := f.objects.data["t1|tfstate:prod"]; !ok {
		t.Fatal("the legacy state was deleted after a refused move")
	}
}

// TestMigrateLegacyStates_RefusesBadInput: an invalid name or no tenant
// is refused before any object is touched.
func TestMigrateLegacyStates_RefusesBadInput(t *testing.T) {
	f := migrationFixture(t)
	if _, err := migrate(f, "prod", "../x"); !errors.Is(err, errInvalidName) {
		t.Fatalf("invalid name: %v, want errInvalidName", err)
	}
	if _, ok := f.objects.data["t1|"+objectKey("prod")]; ok {
		t.Fatal("a valid name was moved beside a refused one")
	}
	if _, err := migrateLegacyStates(context.Background(), f.objects, newLocker(f.locks), "", []string{"prod"}); err == nil {
		t.Fatal("a migration with no tenant was accepted")
	}
	if _, err := MigrateLegacyStates(context.Background(), Config{Objects: f.objects}, "t1", []string{"prod"}); err == nil {
		t.Fatal("a migration with no catalog KV was accepted")
	}
}
