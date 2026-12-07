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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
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
	k.mu.Lock()
	first := key == k.recordKey && !k.marked
	k.marked = k.marked || first
	k.mu.Unlock()
	if first {
		read, err := k.other.Get(ctx, k.tenantID, k.projectID)
		if err != nil {
			k.t.Errorf("second node Get: %v", err)
		} else if _, err := k.other.MarkDeleting(ctx, k.tenantID, k.projectID, read.UpdatedAt); err != nil {
			k.t.Errorf("second node MarkDeleting: %v", err)
		}
	}
	return k.AtomicKVStore.CompareAndSwap(ctx, key, expected, next)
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

	err = store.Update(ctx, &changed)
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

	err = store.Update(ctx, &renamed)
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
	if err := store.Update(ctx, &changed); err != nil {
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
			if err := k.other.Update(ctx, read); err != nil {
				k.t.Errorf("second node Update: %v", err)
			}
		}
	}
	return k.AtomicKVStore.CompareAndSwap(ctx, key, expected, next)
}
