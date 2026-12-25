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
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// markBeforeSwapKV stands in for a second node: the first time the node
// under test swaps the project record, a second projectStore on the same KV
// marks the project deleting first. The update has already read the record,
// so it lands between that read and its write, which recordMu on the first
// node cannot see (go-quicbaas#3109).
type markBeforeSwapKV struct {
	qrdbsdk.AtomicKVStore

	t         *testing.T
	recordKey string
	other     *projectStore
	tenantID  string
	projectID string

	mu     sync.Mutex
	marked bool
}

func (k *markBeforeSwapKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	k.beforeRecordWrite(ctx, key)
	return k.AtomicKVStore.CompareAndSwap(ctx, key, expected, next)
}

func (k *markBeforeSwapKV) CommitIfCurrent(ctx context.Context, guards, puts map[string][]byte) (bool, error) {
	if _, ok := puts[k.recordKey]; ok {
		k.beforeRecordWrite(ctx, k.recordKey)
	}
	return forwardCommitIfCurrent(ctx, k.AtomicKVStore, guards, puts)
}

func (k *markBeforeSwapKV) beforeRecordWrite(ctx context.Context, key string) {
	k.mu.Lock()
	first := key == k.recordKey && !k.marked
	k.marked = k.marked || first
	k.mu.Unlock()
	if first {
		read, err := k.other.Get(ctx, k.tenantID, k.projectID)
		if err != nil {
			k.t.Errorf("second node Get: %v", err)
		} else if _, err := k.other.MarkDeleting(asAPIWriter(ctx), k.tenantID, k.projectID, read.UpdatedAt); err != nil {
			k.t.Errorf("second node MarkDeleting: %v", err)
		}
	}
}

func newUpdateRaceStores(t *testing.T) (*projectStore, *markBeforeSwapKV, *Project) {
	t.Helper()
	inner := guardedMemoryKV(t)
	other, project := newSettleProjectStore(t, inner)
	recordKey, err := projectRecordKey(settleTenant, project.ID)
	if err != nil {
		t.Fatalf("projectRecordKey: %v", err)
	}
	racing := &markBeforeSwapKV{
		AtomicKVStore: inner,
		t:             t,
		recordKey:     recordKey,
		other:         other,
		tenantID:      settleTenant,
		projectID:     project.ID,
	}
	store, ok := NewProjectStore(racing).(*projectStore)
	if !ok {
		t.Fatal("NewProjectStore returned an unexpected type")
	}
	return store, racing, project
}

func assertStillDeleting(t *testing.T, store *projectStore, projectID string) *Project {
	t.Helper()
	current, err := store.Get(context.Background(), settleTenant, projectID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if current.Provisioning.State != ProvisioningStateDeleting {
		t.Fatalf("state = %q, want the deleting mark to survive the racing update", current.Provisioning.State)
	}
	return current
}

func TestProjectStore_UpdateRacingMarkDeletingOnAnotherNodeKeepsTheDeletingState(t *testing.T) {
	ctx := context.Background()
	store, racing, project := newUpdateRaceStores(t)

	read, err := store.Get(ctx, settleTenant, project.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	changed := *read
	changed.Description = "changed while another node deleted it"
	changed.Provisioning.State = ProvisioningStateReady

	err = store.Update(asAPIWriter(ctx), &changed)
	var deleting *ProjectDeletingError
	if !errors.As(err, &deleting) {
		t.Fatalf("Update racing MarkDeleting = %v, want a ProjectDeletingError", err)
	}
	if !racing.marked {
		t.Fatal("the second node never marked the project deleting")
	}
	current := assertStillDeleting(t, store, project.ID)
	if current.Description == changed.Description {
		t.Fatal("the racing update landed on the deleting record")
	}
}

func TestProjectStore_RenameRacingMarkDeletingOnAnotherNodeReleasesTheNewName(t *testing.T) {
	ctx := context.Background()
	store, racing, project := newUpdateRaceStores(t)

	read, err := store.Get(ctx, settleTenant, project.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	renamed := *read
	renamed.Name = "renamed-during-delete"

	err = store.Update(asAPIWriter(ctx), &renamed)
	var deleting *ProjectDeletingError
	if !errors.As(err, &deleting) {
		t.Fatalf("rename racing MarkDeleting = %v, want a ProjectDeletingError", err)
	}
	if !racing.marked {
		t.Fatal("the second node never marked the project deleting")
	}
	current := assertStillDeleting(t, store, project.ID)
	if current.Name != project.Name {
		t.Fatalf("name = %q, want the stored name %q kept", current.Name, project.Name)
	}
	nameKey, err := projectNameIndexKey(settleTenant, renamed.Name)
	if err != nil {
		t.Fatalf("projectNameIndexKey: %v", err)
	}
	if held, err := racing.AtomicKVStore.Get(ctx, nameKey); err == nil && held != nil {
		t.Fatalf("the refused rename left %q reserved for %q", renamed.Name, held)
	}
}

func TestProjectStore_UpdateRetriesALostSwapAndLands(t *testing.T) {
	ctx := context.Background()
	inner := guardedMemoryKV(t)
	other, project := newSettleProjectStore(t, inner)
	recordKey, err := projectRecordKey(settleTenant, project.ID)
	if err != nil {
		t.Fatalf("projectRecordKey: %v", err)
	}
	racing := &changeBeforeSwapKV{AtomicKVStore: inner, recordKey: recordKey, other: other, t: t, projectID: project.ID}
	store, ok := NewProjectStore(racing).(*projectStore)
	if !ok {
		t.Fatal("NewProjectStore returned an unexpected type")
	}

	read, err := store.Get(ctx, settleTenant, project.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	changed := *read
	changed.Description = "the update that lost its first swap"
	if err := store.Update(asAPIWriter(ctx), &changed); err != nil {
		t.Fatalf("Update after a lost swap: %v", err)
	}
	current, err := store.Get(ctx, settleTenant, project.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if current.Description != changed.Description {
		t.Fatalf("description = %q, want the retried update to land", current.Description)
	}
}

// renameBeforeReserveKV runs a second node's whole rename of the project to
// the same new name just before this node reserves that name, so this node
// finds the name already held by the project's ID — the other writer's
// committed index entry — and its own swap then loses to the other's.
type renameBeforeReserveKV struct {
	qrdbsdk.AtomicKVStore

	t         *testing.T
	nameKey   string
	newName   string
	recordKey string
	other     *projectStore
	projectID string

	mu        sync.Mutex
	renamed   bool
	lostSwaps int
}

func (k *renameBeforeReserveKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	k.mu.Lock()
	first := key == k.nameKey && !k.renamed
	k.renamed = k.renamed || first
	k.mu.Unlock()
	if first {
		read, err := k.other.Get(ctx, settleTenant, k.projectID)
		if err != nil {
			k.t.Errorf("second node Get: %v", err)
		} else {
			read.Name = k.newName
			if err := k.other.Update(asAPIWriter(ctx), read); err != nil {
				k.t.Errorf("second node rename: %v", err)
			}
		}
	}
	return k.AtomicKVStore.PutIfAbsent(ctx, key, value)
}

func (k *renameBeforeReserveKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	swapped, err := k.AtomicKVStore.CompareAndSwap(ctx, key, expected, next)
	if err == nil && !swapped && key == k.recordKey {
		k.mu.Lock()
		k.lostSwaps++
		k.mu.Unlock()
	}
	return swapped, err
}

func (k *renameBeforeReserveKV) CommitIfCurrent(ctx context.Context, guards, puts map[string][]byte) (bool, error) {
	committed, err := forwardCommitIfCurrent(ctx, k.AtomicKVStore, guards, puts)
	if _, ok := puts[k.recordKey]; ok && err == nil && !committed {
		k.mu.Lock()
		k.lostSwaps++
		k.mu.Unlock()
	}
	return committed, err
}

// Two nodes rename one project to the same new name. The node whose swap
// loses found the name already held by the project's ID — a reservation it
// did not make — and must leave it: it is the winner's committed index entry.
// Releasing it would leave a record named newName with no name hold, free for
// another project to claim.
func TestProjectStore_ConcurrentRenameToOneNameKeepsTheWinnersReservation(t *testing.T) {
	ctx := context.Background()
	inner := guardedMemoryKV(t)
	other, project := newSettleProjectStore(t, inner)
	recordKey, err := projectRecordKey(settleTenant, project.ID)
	if err != nil {
		t.Fatalf("projectRecordKey: %v", err)
	}
	const newName = "renamed-by-both-nodes"
	nameKey, err := projectNameIndexKey(settleTenant, newName)
	if err != nil {
		t.Fatalf("projectNameIndexKey: %v", err)
	}
	racing := &renameBeforeReserveKV{
		AtomicKVStore: inner,
		t:             t,
		nameKey:       nameKey,
		newName:       newName,
		recordKey:     recordKey,
		other:         other,
		projectID:     project.ID,
	}
	store, ok := NewProjectStore(racing).(*projectStore)
	if !ok {
		t.Fatal("NewProjectStore returned an unexpected type")
	}

	read, err := store.Get(ctx, settleTenant, project.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	renamed := *read
	renamed.Name = newName
	if err := store.Update(asAPIWriter(ctx), &renamed); err != nil {
		t.Fatalf("rename racing the same rename on another node: %v", err)
	}
	if !racing.renamed {
		t.Fatal("the second node never renamed the project")
	}
	if racing.lostSwaps != 1 {
		t.Fatalf("lost record swaps = %d, want exactly one rename's swap to lose", racing.lostSwaps)
	}

	current, err := other.Get(ctx, settleTenant, project.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if current.Name != newName {
		t.Fatalf("name = %q, want %q", current.Name, newName)
	}
	held, err := inner.Get(ctx, nameKey)
	if err != nil || string(held) != project.ID {
		t.Fatalf("name index for %q = %q (err %v), want it held by %q", newName, held, err, project.ID)
	}
	byName, err := other.GetByName(ctx, settleTenant, newName)
	if err != nil {
		t.Fatalf("GetByName(%q): %v", newName, err)
	}
	if byName.ID != project.ID {
		t.Fatalf("GetByName(%q) = %q, want %q", newName, byName.ID, project.ID)
	}
	intruder := newTestProject("proj-intruder", settleTenant, newName)
	err = other.Create(asAPIWriter(ctx), intruder)
	var exists *ProjectAlreadyExistsError
	if !errors.As(err, &exists) {
		t.Fatalf("Create of a second project named %q = %v, want ProjectAlreadyExistsError", newName, err)
	}
}

// renameBeforeSwapKV runs another node's rename of the same project to the
// same name after this node has reserved the name and before its record swap:
// the reverse order of renameBeforeReserveKV.
type renameBeforeSwapKV struct {
	qrdbsdk.AtomicKVStore

	t         *testing.T
	newName   string
	recordKey string
	other     *projectStore
	projectID string

	mu        sync.Mutex
	renamed   bool
	otherErr  error
	otherRead bool
}

func (k *renameBeforeSwapKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	k.beforeRecordWrite(ctx, key)
	return k.AtomicKVStore.CompareAndSwap(ctx, key, expected, next)
}

func (k *renameBeforeSwapKV) CommitIfCurrent(ctx context.Context, guards, puts map[string][]byte) (bool, error) {
	if _, ok := puts[k.recordKey]; ok {
		k.beforeRecordWrite(ctx, k.recordKey)
	}
	return forwardCommitIfCurrent(ctx, k.AtomicKVStore, guards, puts)
}

func (k *renameBeforeSwapKV) beforeRecordWrite(ctx context.Context, key string) {
	k.mu.Lock()
	first := key == k.recordKey && !k.renamed
	k.renamed = k.renamed || first
	k.mu.Unlock()
	if first {
		read, err := k.other.Get(ctx, settleTenant, k.projectID)
		if err != nil {
			k.t.Errorf("second node Get: %v", err)
		} else {
			k.otherRead = true
			read.Name = k.newName
			k.otherErr = k.other.Update(asAPIWriter(ctx), read)
		}
	}
}

// Two nodes rename one project to the same new name, and the second node's
// rename runs after the first has reserved the name but before its swap. The
// second finds the first call's pending hold and refuses without swapping, so
// it can neither land a rename nor delete the first call's reservation; the
// first lands and commits the name.
func TestProjectStore_RenameRacingTheSameRenameAfterItsReservationKeepsTheNameHeld(t *testing.T) {
	ctx := context.Background()
	inner := guardedMemoryKV(t)
	other, project := newSettleProjectStore(t, inner)
	recordKey, err := projectRecordKey(settleTenant, project.ID)
	if err != nil {
		t.Fatalf("projectRecordKey: %v", err)
	}
	const newName = "renamed-by-both-nodes"
	nameKey, err := projectNameIndexKey(settleTenant, newName)
	if err != nil {
		t.Fatalf("projectNameIndexKey: %v", err)
	}
	racing := &renameBeforeSwapKV{
		AtomicKVStore: inner,
		t:             t,
		newName:       newName,
		recordKey:     recordKey,
		other:         other,
		projectID:     project.ID,
	}
	store, ok := NewProjectStore(racing).(*projectStore)
	if !ok {
		t.Fatal("NewProjectStore returned an unexpected type")
	}

	read, err := store.Get(ctx, settleTenant, project.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	renamed := *read
	renamed.Name = newName
	if err := store.Update(asAPIWriter(ctx), &renamed); err != nil {
		t.Fatalf("rename racing the same rename on another node: %v", err)
	}
	if !racing.otherRead {
		t.Fatal("the second node never attempted the rename")
	}
	var storeErr *ProjectStoreError
	if !errors.As(racing.otherErr, &storeErr) {
		t.Fatalf("second node rename = %v, want ProjectStoreError", racing.otherErr)
	}

	held, err := inner.Get(ctx, nameKey)
	if err != nil || string(held) != project.ID {
		t.Fatalf("name index for %q = %q (err %v), want it held by %q", newName, held, err, project.ID)
	}
	byName, err := other.GetByName(ctx, settleTenant, newName)
	if err != nil {
		t.Fatalf("GetByName(%q): %v", newName, err)
	}
	if byName.ID != project.ID {
		t.Fatalf("GetByName(%q) = %q, want %q", newName, byName.ID, project.ID)
	}
	intruder := newTestProject("proj-intruder", settleTenant, newName)
	err = other.Create(asAPIWriter(ctx), intruder)
	var exists *ProjectAlreadyExistsError
	if !errors.As(err, &exists) {
		t.Fatalf("Create of a second project named %q = %v, want ProjectAlreadyExistsError", newName, err)
	}
}

// A rename that crashed after its record swap landed leaves its pending hold
// at the new name. The record carries the name, so GetByName answers it, and
// the next rename releases the hold like a committed entry.
func TestProjectStore_PendingNameHoldOfALandedRenameIsResolvedAndReleased(t *testing.T) {
	ctx := context.Background()
	inner := guardedMemoryKV(t)
	store, project := newSettleProjectStore(t, inner)
	recordKey, err := projectRecordKey(settleTenant, project.ID)
	if err != nil {
		t.Fatalf("projectRecordKey: %v", err)
	}
	const crashedName, nextName = "crashed-rename", "after-crash"
	crashedKey, err := projectNameIndexKey(settleTenant, crashedName)
	if err != nil {
		t.Fatalf("projectNameIndexKey: %v", err)
	}

	landed := *project
	landed.Name = crashedName
	data, perr := marshalProject(&landed)
	if perr != nil {
		t.Fatalf("marshalProject: %v", perr)
	}
	if err := inner.Put(ctx, recordKey, data); err != nil {
		t.Fatalf("write landed record: %v", err)
	}
	if err := inner.Put(ctx, crashedKey, []byte(pendingNameHold(project.ID, "crashed", time.Now().Add(time.Hour)))); err != nil {
		t.Fatalf("write pending hold: %v", err)
	}

	byName, err := store.GetByName(ctx, settleTenant, crashedName)
	if err != nil {
		t.Fatalf("GetByName(%q): %v", crashedName, err)
	}
	if byName.ID != project.ID {
		t.Fatalf("GetByName(%q) = %q, want %q", crashedName, byName.ID, project.ID)
	}

	next := *byName
	next.Name = nextName
	if err := store.Update(asAPIWriter(ctx), &next); err != nil {
		t.Fatalf("rename away from a pending hold: %v", err)
	}
	if held, err := inner.Get(ctx, crashedKey); err == nil && held != nil {
		t.Fatalf("name index for %q = %q after the rename, want it released", crashedName, held)
	}
	if err := store.Create(asAPIWriter(ctx), newTestProject("proj-reuse", settleTenant, crashedName)); err != nil {
		t.Fatalf("Create of a project named %q after release: %v", crashedName, err)
	}
}

// A pending hold whose project does not carry the name is a rename that has
// not landed (or never will): GetByName does not answer it.
func TestProjectStore_PendingNameHoldOfAnUnlandedRenameIsNotFound(t *testing.T) {
	ctx := context.Background()
	inner := guardedMemoryKV(t)
	store, project := newSettleProjectStore(t, inner)
	const pendingName = "not-landed"
	pendingKey, err := projectNameIndexKey(settleTenant, pendingName)
	if err != nil {
		t.Fatalf("projectNameIndexKey: %v", err)
	}
	if err := inner.Put(ctx, pendingKey, []byte(pendingNameHold(project.ID, "in-flight", time.Now().Add(time.Hour)))); err != nil {
		t.Fatalf("write pending hold: %v", err)
	}
	_, err = store.GetByName(ctx, settleTenant, pendingName)
	var notFound *ProjectStoreNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("GetByName(%q) = %v, want ProjectStoreNotFoundError", pendingName, err)
	}
}

// noSwapProjectKV guards a create and a delete but has no CompareAndSwap, so a
// project store over it can create projects and decide names, yet cannot
// guard an update's record write.
type noSwapProjectKV struct {
	interfaces.KVStore
}

func (k *noSwapProjectKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return forwardPutIfAbsent(ctx, k.KVStore, key, value)
}

func (k *noSwapProjectKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	return forwardCompareAndDelete(ctx, k.KVStore, key, expected)
}

// Update over a store that cannot guard the record write is refused, never
// written unconditionally: a blind write would overwrite whatever another
// node changed after the read. A refused rename leaves no reservation for the
// name it asked for.
func TestProjectStore_UpdateRefusesAStoreWithNoGuardedSwap(t *testing.T) {
	ctx := context.Background()
	inner := newFakeTransactionKV()
	kv := &noSwapProjectKV{KVStore: inner}
	store := NewProjectStore(kv)
	if _, ok := store.(*projectStore); !ok {
		t.Fatal("NewProjectStore returned an unexpected type")
	}
	if store.(*projectStore).swapper != nil {
		t.Fatal("the wrapper was supposed to offer no guarded swap")
	}
	project := newTestProject("proj-noswap", "tenant-noswap", "kept-name")
	if err := store.Create(asAPIWriter(ctx), project); err != nil {
		t.Fatalf("Create: %v", err)
	}
	recordKey, err := projectRecordKey(project.TenantID, project.ID)
	if err != nil {
		t.Fatalf("projectRecordKey: %v", err)
	}
	before, err := inner.Get(ctx, recordKey)
	if err != nil {
		t.Fatalf("Get record: %v", err)
	}

	for _, tc := range []struct {
		name   string
		mutate func(p *Project)
	}{
		{name: "same-name update", mutate: func(p *Project) { p.Description = "a blind write" }},
		{name: "rename", mutate: func(p *Project) { p.Name = "refused-name" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			read, err := store.Get(ctx, project.TenantID, project.ID)
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			changed := *read
			tc.mutate(&changed)
			err = store.Update(asAPIWriter(ctx), &changed)
			var storeErr *ProjectStoreError
			if !errors.As(err, &storeErr) {
				t.Fatalf("Update = %v, want a ProjectStoreError", err)
			}
			after, err := inner.Get(ctx, recordKey)
			if err != nil {
				t.Fatalf("Get record: %v", err)
			}
			if string(after) != string(before) {
				t.Fatal("the refused update changed the stored record")
			}
		})
	}

	refusedKey, err := projectNameIndexKey(project.TenantID, "refused-name")
	if err != nil {
		t.Fatalf("projectNameIndexKey: %v", err)
	}
	if held, err := inner.Get(ctx, refusedKey); err == nil && held != nil {
		t.Fatalf("the refused rename left %q reserved for %q", "refused-name", held)
	}
	if _, err := store.GetByName(ctx, project.TenantID, project.Name); err != nil {
		t.Fatalf("GetByName(%q) after the refusals: %v", project.Name, err)
	}
}

// changeBeforeSwapKV lets another node update the record once, just before
// the first swap of the node under test, so that swap is lost and retried.
type changeBeforeSwapKV struct {
	qrdbsdk.AtomicKVStore

	t         *testing.T
	recordKey string
	other     *projectStore
	projectID string

	mu      sync.Mutex
	changed bool
}

func (k *changeBeforeSwapKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	k.beforeRecordWrite(ctx, key)
	return k.AtomicKVStore.CompareAndSwap(ctx, key, expected, next)
}

func (k *changeBeforeSwapKV) CommitIfCurrent(ctx context.Context, guards, puts map[string][]byte) (bool, error) {
	if _, ok := puts[k.recordKey]; ok {
		k.beforeRecordWrite(ctx, k.recordKey)
	}
	return forwardCommitIfCurrent(ctx, k.AtomicKVStore, guards, puts)
}

func (k *changeBeforeSwapKV) beforeRecordWrite(ctx context.Context, key string) {
	k.mu.Lock()
	first := key == k.recordKey && !k.changed
	k.changed = k.changed || first
	k.mu.Unlock()
	if first {
		read, err := k.other.Get(ctx, settleTenant, k.projectID)
		if err != nil {
			k.t.Errorf("second node Get: %v", err)
		} else {
			read.Description = "the other node's change"
			if err := k.other.Update(asAPIWriter(ctx), read); err != nil {
				k.t.Errorf("second node Update: %v", err)
			}
		}
	}
}
