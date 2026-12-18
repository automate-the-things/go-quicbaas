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
