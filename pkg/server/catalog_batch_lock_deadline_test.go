//go:build !integration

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

package server

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/backup"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/statebackend"
)

// holdCatalogBatchLock takes the fallback's lock, as a stalled catalog
// writer holds it, until the test ends.
func holdCatalogBatchLock(t *testing.T) {
	t.Helper()
	unlock, err := lockCatalogBatch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
}

// within runs fn and fails the test when it has not returned in 10 s, so a
// wait that ignores its context fails instead of hanging the suite.
func within(t *testing.T, fn func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the wait for the catalog lock outlived its context")
		return nil
	}
}

// TestCatalogBatchLock_CancelledWaitsLeaveNoGoroutines: waits for the
// fallback's lock that end with their context while a stalled writer holds
// it leave no goroutine behind, however many there are, and the lock is
// free once the writer releases it (#3734).
func TestCatalogBatchLock_CancelledWaitsLeaveNoGoroutines(t *testing.T) {
	unlock, err := lockCatalogBatch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	before := runtime.NumGoroutine()
	for i := 0; i < 200; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
		_, err := lockCatalogBatch(ctx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("wait %d: lockCatalogBatch() error = %v, want the deadline", i, err)
		}
	}
	if after := runtime.NumGoroutine(); after > before+20 {
		t.Fatalf("goroutines after 200 cancelled waits = %d, before = %d", after, before)
	}

	unlock()
	unlock() // a second call does not release a later holder's lock
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	again, err := lockCatalogBatch(ctx)
	if err != nil {
		t.Fatalf("lockCatalogBatch() after the release: %v", err)
	}
	defer again()
	short, cancelShort := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelShort()
	if held, err := lockCatalogBatch(short); err == nil {
		held()
		t.Fatal("lockCatalogBatch() took a held lock")
	}
}

// TestCatalogBatchTransactor_LockWaitEndsWithTheContext: a transaction
// waiting for the fallback's lock, held by a stalled writer, returns its
// context's error when its deadline passes and writes nothing (#3734).
func TestCatalogBatchTransactor_LockWaitEndsWithTheContext(t *testing.T) {
	holdCatalogBatchLock(t)
	batch := &recordingBatch{}
	txn := &catalogBatchTransactor{batch: batch}
	err := within(t, func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := txn.ExecuteTransaction(ctx, &transport.TransactionRequest{SuccessOps: putOps()})
		return err
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ExecuteTransaction() error = %v, want the deadline", err)
	}
	if len(batch.calls) != 0 {
		t.Fatalf("batches written after the deadline = %d, want 0", len(batch.calls))
	}
}

// TestBackupLiveStorage_CatalogLockWaitEndsWithTheContext: a live restore
// of catalog keys waiting for the fallback's lock returns its context's
// error when its deadline passes (#3734).
func TestBackupLiveStorage_CatalogLockWaitEndsWithTheContext(t *testing.T) {
	holdCatalogBatchLock(t)
	fake := &backupBatchFakeKV{backupFakeKV: newBackupFakeKV()}
	store := newBackupLiveStorage(func() (interfaces.KVStore, error) { return fake, nil })
	key := []byte(catalog.DefaultQRDBNamespace + "cat:ns:a")
	err := within(t, func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		return store.WriteBatch(ctx, []backup.KeyValue{{Key: key, Value: []byte("restored")}})
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WriteBatch() error = %v, want the deadline", err)
	}
}

// TestCatalogLockStore_GuardTakeHonorsDeadlineThroughStandaloneCatalog: on
// a real standalone node with no transaction plane, the state backend's
// write guard insert goes through the catalog adapter and the batch
// fallback. While a stalled catalog writer holds the fallback's lock, the
// insert returns when its deadline passes instead of waiting for the
// holder, and it succeeds once the lock is free (#3734).
func TestCatalogLockStore_GuardTakeHonorsDeadlineThroughStandaloneCatalog(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { closeBindingTestNode(t, node) })
	s := standaloneServer(t, node, config.ServerModeStandalone)
	client := node.Client()
	txn, err := s.catalogTransactor(context.Background(), &deadTransactor{}, client.Batch(), client.KV())
	if err != nil {
		t.Fatalf("catalogTransactor() error = %v", err)
	}
	if _, ok := txn.(*catalogBatchTransactor); !ok {
		t.Fatalf("catalogTransactor() = %T, want *catalogBatchTransactor", txn)
	}
	kv, err := catalog.NewQRDBKV(client.KV(), txn, catalog.DefaultQRDBNamespace)
	if err != nil {
		t.Fatalf("NewQRDBKV() error = %v", err)
	}
	locks, err := statebackend.NewCatalogLockStore(kv)
	if err != nil {
		t.Fatal(err)
	}
	const key = "statebackend/guard/tenant1/s"

	unlock, err := lockCatalogBatch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	err = within(t, func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		_, err := locks.PutIfAbsent(ctx, key, []byte("guard"))
		return err
	})
	unlock()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("PutIfAbsent() under a held catalog lock error = %v, want the deadline", err)
	}
	if _, err := locks.Get(context.Background(), key); err == nil {
		t.Fatal("the guard was stored after its deadline")
	}

	ok, err := locks.PutIfAbsent(context.Background(), key, []byte("guard"))
	if err != nil || !ok {
		t.Fatalf("PutIfAbsent() with the lock free = %v, %v; want stored", ok, err)
	}
}
