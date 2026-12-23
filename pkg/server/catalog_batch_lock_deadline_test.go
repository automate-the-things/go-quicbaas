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
	"crypto/sha256"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/backup"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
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

// TestCatalogLockStore_StandaloneFallbackRefusesStateRecords: on a real
// standalone node with no transaction plane, the state backend's guard
// insert and a catalog write conditional on a guard go through the catalog
// adapter and the batch fallback, which cannot make them one transaction
// with their condition: both are refused and store nothing, while plain
// catalog writes still commit (#3734).
func TestCatalogLockStore_StandaloneFallbackRefusesStateRecords(t *testing.T) {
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
	ctx := context.Background()
	const guardKey = "statebackend/guard/tenant1/s"

	ok, err := locks.PutIfAbsent(ctx, guardKey, []byte("guard"))
	if !errors.Is(err, errRecordOnBatchFallback) || ok {
		t.Fatalf("PutIfAbsent() on the fallback = %v, %v; want refused", ok, err)
	}
	if !service.IsUnavailable(err) {
		t.Fatalf("PutIfAbsent() on the fallback error = %v, want unavailable (503)", err)
	}
	if _, err := locks.Get(ctx, guardKey); err == nil {
		t.Fatal("a refused guard insert stored the guard")
	}

	store, err := catalog.NewKVStorage(kv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	key := "tenant/tenant1/_tfstate:s"
	sum := sha256.Sum256([]byte(key))
	entry := catalog.NewCatalogEntry(key, 1, sum[:])
	entry.PrimaryStore = catalog.StoreLocation{Store: "local", ObjectRef: "/data/" + key}
	entry.TenantID = "tenant1"
	guarded := catalog.WithCommitExpectation(ctx, guardKey, []byte("guard"))
	if err := store.PutEntry(guarded, entry); !errors.Is(err, errRecordOnBatchFallback) {
		t.Fatalf("guarded PutEntry() on the fallback error = %v, want refused", err)
	}
	if _, err := store.GetEntry(ctx, key); err == nil {
		t.Fatal("a refused guarded catalog write stored its entry")
	}

	catalogRoundTrip(t, kv)
}

// TestCatalogBatchTransactor_RefusesRecordsBesideTheCatalog: a compare on,
// or a write of, a record in the catalog's namespace but outside its own
// keys is refused before the lock and the batch; catalog keys pass (#3734).
func TestCatalogBatchTransactor_RefusesRecordsBesideTheCatalog(t *testing.T) {
	record := catalog.DefaultQRDBNamespace + "statebackend/guard/tenant1/s"
	own := catalog.DefaultQRDBNamespace + catalog.PrefixCatalog + "tenant/tenant1/docs:a"
	for name, req := range map[string]*transport.TransactionRequest{
		"compare": {Compares: []transport.Compare{valueCompare(record, "guard")}, SuccessOps: []transport.Op{{Type: transport.OpPut, Key: []byte(own), Value: []byte("v")}}},
		"write":   {SuccessOps: []transport.Op{{Type: transport.OpPut, Key: []byte(record), Value: []byte("guard")}}},
	} {
		t.Run(name, func(t *testing.T) {
			batch := &recordingBatch{}
			txn := &catalogBatchTransactor{batch: batch, kv: &mapReader{values: map[string][]byte{record: []byte("guard")}}}
			if _, err := txn.ExecuteTransaction(context.Background(), req); !errors.Is(err, errRecordOnBatchFallback) {
				t.Fatalf("ExecuteTransaction() error = %v, want refused", err)
			}
			if len(batch.calls) != 0 {
				t.Fatalf("batches written = %d, want 0", len(batch.calls))
			}
		})
	}

	batch := &recordingBatch{}
	txn := &catalogBatchTransactor{batch: batch, kv: &mapReader{values: map[string][]byte{own: []byte("v")}}}
	resp, err := txn.ExecuteTransaction(context.Background(), &transport.TransactionRequest{
		Compares:   []transport.Compare{valueCompare(own, "v")},
		SuccessOps: []transport.Op{{Type: transport.OpPut, Key: []byte(own), Value: []byte("w")}},
	})
	if err != nil || !resp.Succeeded || len(batch.calls) != 1 {
		t.Fatalf("catalog-key transaction = %v, %v, %d batches; want one applied", resp, err, len(batch.calls))
	}
}
