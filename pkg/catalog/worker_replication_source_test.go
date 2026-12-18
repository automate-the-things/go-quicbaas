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

package catalog

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"
)

// newSourceTestWorker returns a replication worker over a catalog holding
// key "ns:k" stored as obj1 on "primary", and the replica target's storage.
func newSourceTestWorker(t *testing.T) (*ReplicationWorker, *mockCatalogManager, *mockStorage, *CatalogEntry) {
	t.Helper()
	cat := newMockCatalogManager()
	backends := newMockBackendManager()
	src, dst := newMockStorage(), newMockStorage()
	backends.addBackend("primary", src)
	backends.addBackend("replica", dst)
	data := []byte("v1")
	sum := sha256.Sum256(data)
	src.putRaw("obj1", data)
	entry := &CatalogEntry{Key: "ns:k", Checksum: sum[:], PrimaryStore: StoreLocation{Store: "primary", ObjectRef: "obj1", Status: LocationStatusActive}}
	if err := cat.Put(context.Background(), entry); err != nil {
		t.Fatal(err)
	}
	cfg := &WorkerConfig{Workers: 1, BatchSize: 1, PollInterval: time.Second, RetryDelay: time.Millisecond, RetryBackoffMultiplier: 1, TaskTimeout: 5 * time.Second}
	w, err := NewReplicationWorker(cat, backends, cfg, &mockLogger{})
	if err != nil {
		t.Fatal(err)
	}
	return w, cat, dst, entry.Clone()
}

// TestReplicateToTarget_SupersededSourceIsNotPublished: the object is
// overwritten while its replica is copied. The replica of the old object is
// not attached to the new entry, and its copy is removed (#3759).
func TestReplicateToTarget_SupersededSourceIsNotPublished(t *testing.T) {
	w, cat, dst, snapshot := newSourceTestWorker(t)
	sum := sha256.Sum256([]byte("v2"))
	replacement := &CatalogEntry{Key: "ns:k", Checksum: sum[:], PrimaryStore: StoreLocation{Store: "primary", ObjectRef: "obj2", Status: LocationStatusActive}}
	if err := cat.Put(context.Background(), replacement); err != nil {
		t.Fatal(err)
	}

	err := w.replicateToTarget(context.Background(), snapshot, []byte("v1"), "replica")
	if !errors.Is(err, ErrReplicaSourceSuperseded) {
		t.Fatalf("replicateToTarget = %v, want ErrReplicaSourceSuperseded", err)
	}
	cur, err := cat.Get(context.Background(), "ns:k")
	if err != nil {
		t.Fatal(err)
	}
	if len(cur.Replicas) != 0 {
		t.Fatalf("a replica of the overwritten object was attached to the new entry: %+v", cur.Replicas)
	}
	dst.mu.Lock()
	defer dst.mu.Unlock()
	if len(dst.data) != 0 {
		t.Fatalf("the unpublished replica copy was left on the target: %d objects", len(dst.data))
	}
}

// TestReplicateToTarget_CurrentSourceIsPublished: a replica of the current
// object is attached.
func TestReplicateToTarget_CurrentSourceIsPublished(t *testing.T) {
	w, cat, _, snapshot := newSourceTestWorker(t)
	if err := w.replicateToTarget(context.Background(), snapshot, []byte("v1"), "replica"); err != nil {
		t.Fatalf("replicateToTarget: %v", err)
	}
	cur, err := cat.Get(context.Background(), "ns:k")
	if err != nil {
		t.Fatal(err)
	}
	if len(cur.Replicas) != 1 || cur.Replicas[0].Store != "replica" {
		t.Fatalf("replicas = %+v, want one on replica", cur.Replicas)
	}
}


// applyHookKV runs hook once, before the first batch it applies, so a test
// can land another writer's commit between a read and the commit built on it.
type applyHookKV struct {
	KV
	hook func()
}

func (h *applyHookKV) Apply(ctx context.Context, batch *KVBatch) error {
	if hook := h.hook; hook != nil {
		h.hook = nil
		hook()
	}
	return h.KV.Apply(ctx, batch)
}

// TestReplicateToTarget_OverwriteOnAnotherManagerIsNotReplaced: two catalog
// managers share one KV store, as two nodes do. The replication worker of
// the first checks the replica's source and builds its update; the second
// overwrites the entry just before that update commits. The update commits
// nothing, its source check runs again on the overwrite and refuses it, and
// the overwrite stands, with no replica of the old object (#3766).
func TestReplicateToTarget_OverwriteOnAnotherManagerIsNotReplaced(t *testing.T) {
	ctx := context.Background()
	base := NewMemoryKV()
	hooked := &applyHookKV{KV: base}
	newManager := func(kv KV) CatalogManager {
		st, err := NewKVStorage(kv)
		if err != nil {
			t.Fatal(err)
		}
		m, err := NewCatalogManager(&ManagerConfig{Storage: st, Logger: &mockLogger{}})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	nodeA, nodeB := newManager(hooked), newManager(base)

	entryFor := func(ref string, data []byte) *CatalogEntry {
		sum := sha256.Sum256(data)
		e := NewCatalogEntry("ns:k", int64(len(data)), sum[:])
		e.PrimaryStore = StoreLocation{Store: "primary", ObjectRef: ref, Status: LocationStatusActive}
		return e
	}
	if err := nodeA.Put(ctx, entryFor("obj1", []byte("v1"))); err != nil {
		t.Fatal(err)
	}
	snapshot, err := nodeA.Get(ctx, "ns:k")
	if err != nil {
		t.Fatal(err)
	}

	backends := newMockBackendManager()
	dst := newMockStorage()
	backends.addBackend("replica", dst)
	cfg := &WorkerConfig{Workers: 1, BatchSize: 1, PollInterval: time.Second, RetryDelay: time.Millisecond, RetryBackoffMultiplier: 1, TaskTimeout: 5 * time.Second}
	w, err := NewReplicationWorker(nodeA, backends, cfg, &mockLogger{})
	if err != nil {
		t.Fatal(err)
	}

	hooked.hook = func() {
		if err := nodeB.Put(ctx, entryFor("obj2", []byte("v2"))); err != nil {
			t.Errorf("overwrite on the other manager: %v", err)
		}
	}
	err = w.replicateToTarget(ctx, snapshot, []byte("v1"), "replica")
	if !errors.Is(err, ErrReplicaSourceSuperseded) {
		t.Fatalf("replicateToTarget = %v, want ErrReplicaSourceSuperseded", err)
	}
	cur, err := nodeB.Get(ctx, "ns:k")
	if err != nil {
		t.Fatal(err)
	}
	if cur.PrimaryStore.ObjectRef != "obj2" {
		t.Fatalf("primary = %q, want the overwrite obj2: the stale update replaced it", cur.PrimaryStore.ObjectRef)
	}
	if len(cur.Replicas) != 0 {
		t.Fatalf("a replica of the overwritten object was attached: %+v", cur.Replicas)
	}
}
