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
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/objectstore"
)

const retryTestKey = "ns:k"

// putHookStore runs onPut with the number of the write, counted from 1,
// before each write, and fails the write with the error it returns.
type putHookStore struct {
	*mockStorage
	puts  atomic.Int64
	onPut func(n int64) error
}

func (s *putHookStore) PutWithContext(ctx context.Context, key string, data io.Reader) error {
	if err := s.onPut(s.puts.Add(1)); err != nil {
		return err
	}
	return s.mockStorage.PutWithContext(ctx, key, data)
}

// retryTestEntry returns the entry of data, stored as ref on "primary".
func retryTestEntry(ref string, data []byte) *CatalogEntry {
	sum := sha256.Sum256(data)
	return &CatalogEntry{
		Key:          retryTestKey,
		Checksum:     sum[:],
		PrimaryStore: StoreLocation{Store: "primary", ObjectRef: ref, Status: LocationStatusActive},
	}
}

// startRetryTestWorker starts a replication worker that retries once, over a
// catalog holding retryTestKey as obj1 on "primary", and the given targets.
func startRetryTestWorker(t *testing.T, targets map[string]objectstore.Store) (*ReplicationWorker, *mockCatalogManager) {
	t.Helper()
	cat := newMockCatalogManager()
	backends := newMockBackendManager()
	src := newMockStorage()
	src.putRaw("obj1", []byte("v1"))
	backends.addBackend("primary", src)
	for name, store := range targets {
		backends.addBackend(name, store)
	}
	if err := cat.Put(context.Background(), retryTestEntry("obj1", []byte("v1"))); err != nil {
		t.Fatal(err)
	}
	cfg := &WorkerConfig{
		Workers: 1, BatchSize: 1, PollInterval: time.Millisecond, MaxRetries: 1,
		RetryDelay: time.Millisecond, RetryBackoffMultiplier: 1, TaskTimeout: 5 * time.Second,
	}
	w, err := NewReplicationWorker(cat, backends, cfg, &mockLogger{})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Stop(); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
	return w, cat
}

// replicateAndWait enqueues the replication of retryTestKey to targets and
// waits until the worker has processed or failed the task.
func replicateAndWait(t *testing.T, w *ReplicationWorker, cat *mockCatalogManager, targets ...string) {
	t.Helper()
	if err := cat.EnqueueReplication(context.Background(), retryTestKey, targets, 1); err != nil {
		t.Fatal(err)
	}
	metrics := w.Metrics()
	deadline := time.Now().Add(10 * time.Second)
	for metrics.TasksProcessed.Load()+metrics.TasksFailed.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the replication task did not end within 10 seconds")
		}
		time.Sleep(time.Millisecond)
	}
}

// requireTaskCounts checks how the worker counted its only task.
func requireTaskCounts(t *testing.T, w *ReplicationWorker, processed, failed, retried int64) {
	t.Helper()
	m := w.Metrics()
	gotProcessed, gotFailed, gotRetried := m.TasksProcessed.Load(), m.TasksFailed.Load(), m.TasksRetried.Load()
	if gotProcessed != processed || gotFailed != failed || gotRetried != retried {
		t.Fatalf("processed, failed, retried = %d, %d, %d, want %d, %d, %d",
			gotProcessed, gotFailed, gotRetried, processed, failed, retried)
	}
}

// requireReplicas checks the stores that hold a replica of retryTestKey.
func requireReplicas(t *testing.T, cat *mockCatalogManager, want ...string) {
	t.Helper()
	cur, err := cat.Get(context.Background(), retryTestKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(cur.Replicas) != len(want) {
		t.Fatalf("replicas = %+v, want on %v", cur.Replicas, want)
	}
	for i, store := range want {
		if cur.Replicas[i].Store != store {
			t.Fatalf("replicas = %+v, want on %v", cur.Replicas, want)
		}
	}
}

// requireStoredBlobs checks how many objects store holds.
func requireStoredBlobs(t *testing.T, store *mockStorage, want int) {
	t.Helper()
	keys, err := store.List("")
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != want {
		t.Fatalf("the target holds %d objects, want %d: %v", len(keys), want, keys)
	}
}

// TestReplicationWorker_TargetFailureIsRetried: a target that fails is tried
// again, and a task whose target still fails after the last retry is counted
// as failed, not as processed (#4197).
func TestReplicationWorker_TargetFailureIsRetried(t *testing.T) {
	t.Run("target recovers", func(t *testing.T) {
		dst := &putHookStore{mockStorage: newMockStorage(), onPut: func(n int64) error {
			if n == 1 {
				return errors.New("target unavailable")
			}
			return nil
		}}
		w, cat := startRetryTestWorker(t, map[string]objectstore.Store{"replica": dst})
		replicateAndWait(t, w, cat, "replica")
		requireTaskCounts(t, w, 1, 0, 1)
		requireReplicas(t, cat, "replica")
		requireStoredBlobs(t, dst.mockStorage, 1)
	})

	t.Run("target always fails", func(t *testing.T) {
		dst := newMockStorageWithError()
		dst.putErr = errors.New("target unavailable")
		w, cat := startRetryTestWorker(t, map[string]objectstore.Store{"replica": dst})
		replicateAndWait(t, w, cat, "replica")
		requireTaskCounts(t, w, 0, 1, 1)
		requireReplicas(t, cat)
	})

	t.Run("other target keeps its one copy", func(t *testing.T) {
		bad, good := newMockStorageWithError(), newMockStorage()
		bad.putErr = errors.New("target unavailable")
		w, cat := startRetryTestWorker(t, map[string]objectstore.Store{"bad": bad, "good": good})
		replicateAndWait(t, w, cat, "bad", "good")
		requireTaskCounts(t, w, 0, 1, 1)
		requireReplicas(t, cat, "good")
		requireStoredBlobs(t, good, 1)
	})
}

// TestReplicationWorker_SupersededSourceIsNotRetried: the object is
// overwritten while its replica is written. The overwrite enqueues its own
// replication, so this task ends without a retry and attaches nothing.
func TestReplicationWorker_SupersededSourceIsNotRetried(t *testing.T) {
	var cat *mockCatalogManager
	dst := &putHookStore{mockStorage: newMockStorage(), onPut: func(n int64) error {
		if n > 1 {
			return nil
		}
		return cat.Put(context.Background(), retryTestEntry("obj2", []byte("v2")))
	}}
	w, started := startRetryTestWorker(t, map[string]objectstore.Store{"replica": dst})
	cat = started // read by the worker only after the task is enqueued
	replicateAndWait(t, w, cat, "replica")
	requireTaskCounts(t, w, 1, 0, 0)
	requireReplicas(t, cat)
}

// TestReplicateToTarget_AlreadyAttachedLeavesNoCopy: another task attached a
// replica on the target after this one read the entry. The copy this one
// wrote is referenced by nothing, so it is deleted (#4197).
func TestReplicateToTarget_AlreadyAttachedLeavesNoCopy(t *testing.T) {
	w, cat, dst, snapshot := newSourceTestWorker(t)
	attached := &StoreLocation{Store: "replica", ObjectRef: "attached", Status: LocationStatusActive}
	if err := cat.AddLocation(context.Background(), snapshot.Key, attached); err != nil {
		t.Fatal(err)
	}
	if err := w.replicateToTarget(context.Background(), snapshot, []byte("v1"), "replica"); err != nil {
		t.Fatalf("replicateToTarget: %v", err)
	}
	cur, err := cat.Get(context.Background(), snapshot.Key)
	if err != nil {
		t.Fatal(err)
	}
	if len(cur.Replicas) != 1 || cur.Replicas[0].ObjectRef != attached.ObjectRef {
		t.Fatalf("replicas = %+v, want only the one attached before", cur.Replicas)
	}
	requireStoredBlobs(t, dst, 0)
}
