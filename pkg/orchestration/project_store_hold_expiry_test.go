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
	"strings"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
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
	if err := f.store.Create(asAPIWriter(f.ctx), f.q); err != nil {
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
	return f.store.Update(asAPIWriter(f.ctx), &renamed)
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
	f.expire()

	cleared, err := f.store.ClearExpiredNameHolds(f.ctx)
	if err != nil || cleared != 1 {
		t.Fatalf("ClearExpiredNameHolds = %d, %v; want 1, nil", cleared, err)
	}
	if raw, err := f.inner.Get(f.ctx, f.nameKey(t, "target")); err == nil && raw != nil {
		t.Fatalf("name key still holds %q after the pass", raw)
	}
	if err := f.store.Create(asAPIWriter(f.ctx), newTestProject("proj-new", settleTenant, "target")); err != nil {
		t.Fatalf("Create a project named target after the pass: %v", err)
	}
}

// failingHoldDeleter is a guarded delete that always fails, so every clear the
// start-up pass attempts fails.
type failingHoldDeleter struct{ calls int }

func (d *failingHoldDeleter) CompareAndDelete(context.Context, string, []byte) (bool, error) {
	d.calls++
	return false, errProjectKVFailure
}

func TestProjectStore_ClearExpiredNameHoldsReportsEveryFailure(t *testing.T) {
	f := newHoldExpiryFixture(t)
	f.plantCrashedRename(t, "target")
	f.plantCrashedRename(t, "target-two")
	f.expire()
	deleter := &failingHoldDeleter{}
	f.store.deleter = deleter

	cleared, err := f.store.ClearExpiredNameHolds(f.ctx)
	if err == nil {
		t.Fatalf("ClearExpiredNameHolds = %d, nil; want the failures reported", cleared)
	}
	if cleared != 0 {
		t.Errorf("cleared = %d, want 0", cleared)
	}
	if deleter.calls != 2 {
		t.Errorf("CompareAndDelete called %d times, want 2: the pass must try every expired hold", deleter.calls)
	}
	if !strings.Contains(err.Error(), "2 of 2") {
		t.Errorf("error %q does not say 2 of 2 holds failed", err)
	}
	joined, ok := errors.Unwrap(err).(interface{ Unwrap() []error })
	if !ok {
		t.Fatalf("error %T does not wrap the joined failures", errors.Unwrap(err))
	}
	failures := joined.Unwrap()
	if len(failures) != 2 {
		t.Fatalf("joined %d failures, want 2", len(failures))
	}
	for i, failure := range failures {
		var storeErr *ProjectStoreError
		if !errors.As(failure, &storeErr) || !strings.Contains(storeErr.Message, errProjectKVFailure.Error()) {
			t.Errorf("failure %d = %v; want a ProjectStoreError carrying the delete's error", i, failure)
		}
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

// stallingKV runs stall once, before the first guarded swap it is asked for:
// for a rename that is the record swap, which runs after the name hold is
// written. It stands for a node that stalls between reserve and swap.
type stallingKV struct {
	qrdbsdk.AtomicKVStore
	stall func()
}

func (k *stallingKV) CommitIfCurrent(ctx context.Context, guards, puts map[string][]byte) (bool, error) {
	if stall := k.stall; stall != nil {
		k.stall = nil
		stall()
	}
	return forwardCommitIfCurrent(ctx, k.AtomicKVStore, guards, puts)
}

// forwardCommitIfCurrent hands a test wrapper's transaction to the store it
// wraps, refusing as a store without one would.
func forwardCommitIfCurrent(ctx context.Context, inner any, guards, puts map[string][]byte) (bool, error) {
	transactor, ok := inner.(guardedTransactor)
	if !ok {
		return false, kvstore.ErrNoTransaction
	}
	return transactor.CommitIfCurrent(ctx, guards, puts)
}

func TestProjectStore_StalledRenameLosesAnExpiredHold(t *testing.T) {
	f := newHoldExpiryFixture(t)
	stalling := &stallingKV{AtomicKVStore: f.inner}
	// The stalled node: its own store over the same keyspace, so its name
	// lock does not serialize the other node's rename.
	stalled, ok := NewProjectStore(stalling).(*projectStore)
	if !ok {
		t.Fatal("NewProjectStore returned an unexpected type")
	}
	stalled.now = func() time.Time { return f.clock }
	stalling.stall = func() {
		f.expire()
		if err := f.renameTo(t, f.q.ID, "target"); err != nil {
			t.Fatalf("rename q to target past p's expired hold: %v", err)
		}
	}

	read, err := stalled.Get(f.ctx, settleTenant, f.p.ID)
	if err != nil {
		t.Fatalf("Get p: %v", err)
	}
	renamed := *read
	renamed.Name = "target"
	err = stalled.Update(asAPIWriter(f.ctx), &renamed)
	var exists *ProjectAlreadyExistsError
	if !errors.As(err, &exists) {
		t.Fatalf("stalled rename = %v; want ProjectAlreadyExistsError", err)
	}

	owner, err := f.store.GetByName(f.ctx, settleTenant, "target")
	if err != nil || owner.ID != f.q.ID {
		t.Fatalf("GetByName(target) = %v, %v; want %s", owner, err, f.q.ID)
	}
	p, err := f.store.Get(f.ctx, settleTenant, f.p.ID)
	if err != nil || p.Name != f.p.Name {
		t.Fatalf("p after the stalled rename = %v, %v; want name %q", p, err, f.p.Name)
	}
	all, err := f.store.ListByTenant(f.ctx, settleTenant)
	if err != nil {
		t.Fatalf("ListByTenant: %v", err)
	}
	carriers := 0
	for _, project := range all {
		if project.Name == "target" {
			carriers++
		}
	}
	if carriers != 1 {
		t.Fatalf("%d projects carry target; want exactly 1", carriers)
	}
}
