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

package orchestration

import (
	"context"
	"errors"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// holdExpiryFixture is a store with two live projects, p and q, on a fixed
// clock the test advances, and the inner KV to plant a crashed rename's hold.
type holdExpiryFixture struct {
	ctx   context.Context
	inner qrdbsdk.AtomicKVStore
	store *projectStore
	p, q  *Project
	clock time.Time
}

func newHoldExpiryFixture(t *testing.T) *holdExpiryFixture {
	t.Helper()
	f := &holdExpiryFixture{ctx: context.Background(), inner: guardedMemoryKV(t)}
	f.store, f.p = newSettleProjectStore(t, f.inner)
	f.clock = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	f.store.now = func() time.Time { return f.clock }
	f.q = newTestProject("proj-other", settleTenant, "other")
	if err := f.store.Create(f.ctx, f.q); err != nil {
		t.Fatalf("Create q: %v", err)
	}
	return f
}

func (f *holdExpiryFixture) nameKey(t *testing.T, name string) string {
	t.Helper()
	key, err := projectNameIndexKey(settleTenant, name)
	if err != nil {
		t.Fatalf("projectNameIndexKey(%q): %v", name, err)
	}
	return key
}

// plantCrashedRename writes exactly what p's rename to name writes before its
// record swap, and leaves p's record unchanged: a rename that crashed there.
func (f *holdExpiryFixture) plantCrashedRename(t *testing.T, name string) string {
	t.Helper()
	hold := pendingNameHold(f.p.ID, "crashed", f.clock.Add(renameHoldTTL))
	if err := f.inner.Put(f.ctx, f.nameKey(t, name), []byte(hold)); err != nil {
		t.Fatalf("plant pending hold: %v", err)
	}
	return hold
}

func (f *holdExpiryFixture) renameTo(t *testing.T, projectID, name string) error {
	t.Helper()
	read, err := f.store.Get(f.ctx, settleTenant, projectID)
	if err != nil {
		t.Fatalf("Get(%q): %v", projectID, err)
	}
	renamed := *read
	renamed.Name = name
	return f.store.Update(f.ctx, &renamed)
}

func (f *holdExpiryFixture) expire() {
	f.clock = f.clock.Add(renameHoldTTL + time.Second)
}

func TestProjectStore_UnexpiredPendingHoldStillBlocksTheName(t *testing.T) {
	f := newHoldExpiryFixture(t)
	hold := f.plantCrashedRename(t, "target")

	var exists *ProjectAlreadyExistsError
	if err := f.renameTo(t, f.q.ID, "target"); !errors.As(err, &exists) {
		t.Fatalf("rename q to a held name = %v, want ProjectAlreadyExistsError", err)
	}
	var storeErr *ProjectStoreError
	if err := f.renameTo(t, f.p.ID, "target"); !errors.As(err, &storeErr) {
		t.Fatalf("rename p to its own pending name = %v, want ProjectStoreError", err)
	}
	cleared, err := f.store.ClearExpiredNameHolds(f.ctx)
	if err != nil || cleared != 0 {
		t.Fatalf("ClearExpiredNameHolds = %d, %v; want 0, nil", cleared, err)
	}
	raw, err := f.inner.Get(f.ctx, f.nameKey(t, "target"))
	if err != nil || string(raw) != hold {
		t.Fatalf("hold after the pass = %q, %v; want %q", raw, err, hold)
	}
}

func TestProjectStore_ExpiredPendingHoldOfACrashedRenameIsClearedByTheNextRename(t *testing.T) {
	f := newHoldExpiryFixture(t)
	f.plantCrashedRename(t, "target")
	f.expire()

	if err := f.renameTo(t, f.q.ID, "target"); err != nil {
		t.Fatalf("rename q to a name with an expired hold: %v", err)
	}
	got, err := f.store.GetByName(f.ctx, settleTenant, "target")
	if err != nil {
		t.Fatalf("GetByName(target): %v", err)
	}
	if got.ID != f.q.ID {
		t.Fatalf("GetByName(target) = %q, want %q", got.ID, f.q.ID)
	}
}

func TestProjectStore_ExpiredPendingHoldIsClearedByTheStartupPass(t *testing.T) {
	f := newHoldExpiryFixture(t)
	f.plantCrashedRename(t, "target")
	legacyKey := f.nameKey(t, "legacy-target")
	if err := f.inner.Put(f.ctx, legacyKey, []byte(f.p.ID+"/renaming/legacy")); err != nil {
		t.Fatalf("plant legacy hold: %v", err)
	}
	f.expire()

	cleared, err := f.store.ClearExpiredNameHolds(f.ctx)
	if err != nil || cleared != 2 {
		t.Fatalf("ClearExpiredNameHolds = %d, %v; want 2, nil", cleared, err)
	}
	for _, key := range []string{f.nameKey(t, "target"), legacyKey} {
		if raw, err := f.inner.Get(f.ctx, key); err == nil && raw != nil {
			t.Fatalf("name key %q still holds %q after the pass", key, raw)
		}
	}
	if err := f.store.Create(f.ctx, newTestProject("proj-new", settleTenant, "target")); err != nil {
		t.Fatalf("Create a project named target after the pass: %v", err)
	}
}

func TestProjectStore_ExpiredPendingHoldOfALandedRenameIsKept(t *testing.T) {
	f := newHoldExpiryFixture(t)
	f.plantCrashedRename(t, f.p.Name)
	f.expire()

	cleared, err := f.store.ClearExpiredNameHolds(f.ctx)
	if err != nil || cleared != 0 {
		t.Fatalf("ClearExpiredNameHolds = %d, %v; want 0, nil", cleared, err)
	}
	got, err := f.store.GetByName(f.ctx, settleTenant, f.p.Name)
	if err != nil {
		t.Fatalf("GetByName(%q): %v", f.p.Name, err)
	}
	if got.ID != f.p.ID {
		t.Fatalf("GetByName(%q) = %q, want %q", f.p.Name, got.ID, f.p.ID)
	}
}
