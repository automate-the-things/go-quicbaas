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
	"bytes"
	"context"
	"reflect"
	"strconv"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	sdknode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/qrdbnode"
)

// The qrdb backends below run a real go-qrdb node under the same
// consensus-arbitration carve-out as storage_contract_test.go: what is under
// test is that the store evaluates a batch's conditions and its operations
// as one transaction, which a double would not prove.

// kvBackend names a KV the catalog runs on in production or in tests.
type kvBackend struct {
	name  string
	newKV func(t *testing.T) KV
}

// updateIndexBackends returns the in-memory KV and the go-qrdb adapter over
// both of go-qrdb's write paths: the Raft transaction path of a clustered
// node and the engine-direct batch path of a standalone node.
func updateIndexBackends() []kvBackend {
	return []kvBackend{
		{name: "memory", newKV: func(*testing.T) KV { return NewMemoryKV() }},
		{name: "qrdb-raft", newKV: func(t *testing.T) KV {
			t.Helper()
			n := qrdbnode.Shared(t)
			return newNamespacedQRDBKV(t, n.KV, n.Transaction)
		}},
		{name: "qrdb-standalone", newKV: func(t *testing.T) KV {
			t.Helper()
			c := standaloneQRDBClient(t)
			return newNamespacedQRDBKV(t, c.KV(), c.Transaction())
		}},
	}
}

func newNamespacedQRDBKV(t *testing.T, kv transport.KVClient, txn transport.TransactionClient) KV {
	t.Helper()
	ns := "__sys:catalog-test/" + strconv.FormatUint(contractNamespaces.Add(1), 10) + "/"
	q, err := NewQRDBKV(kv, txn, ns)
	if err != nil {
		t.Fatalf("NewQRDBKV() error = %v", err)
	}
	return q
}

// standaloneQRDBClient starts a standalone go-qrdb node (memory backend) for
// the test and returns its in-process client.
func standaloneQRDBClient(t *testing.T) *qrdbsdk.Client {
	t.Helper()
	cfg := &qrdbsdk.DaemonConfig{}
	cfg.Raft.DataDir = t.TempDir()
	cfg.Databases = []qrdbsdk.DaemonDatabaseConfig{
		{Name: "default", Engine: "mvcc", Backend: "memory"},
	}
	cfg.Protocols.REST = false
	cfg.Protocols.GRPC = false
	cfg.Protocols.QUIC = false
	cfg.Protocols.Unix = false
	cfg.Protocols.MCP = false
	node, err := sdknode.NewStandaloneNode(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("NewStandaloneNode() error = %v", err)
	}
	t.Cleanup(func() { _ = node.Close() })
	return node.Client()
}

func newStorageOver(t *testing.T, kv KV) Storage {
	t.Helper()
	st, err := NewKVStorage(kv)
	if err != nil {
		t.Fatalf("NewKVStorage() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// racingKV runs before, once, ahead of the next Apply, so a second writer
// can commit between a storage write's read and its commit. It counts the
// applies the store refused on a failed condition.
type racingKV struct {
	KV
	before    func()
	conflicts int
}

func (r *racingKV) Apply(ctx context.Context, batch *KVBatch) error {
	if f := r.before; f != nil {
		r.before = nil
		f()
	}
	err := r.KV.Apply(ctx, batch)
	if isKVConflict(err) {
		r.conflicts++
	}
	return err
}

// midUpdateIndexEntry is the concurrent writer's entry: every indexed field
// differs from both oldUpdateIndexEntry and newUpdateIndexEntry.
func midUpdateIndexEntry() *CatalogEntry {
	return updateIndexEntry(updateIndexKey, "tenant-c", StatusPending, "v3", "mid", "store-c", "key-c")
}

// assertNoMidIndexes checks that no index row of midUpdateIndexEntry is left.
func assertNoMidIndexes(t *testing.T, idx IndexManager) {
	t.Helper()
	ctx := context.Background()
	res, err := idx.ListByTenant(ctx, "tenant-c", nil)
	assertIndexKeys(t, "ListByTenant(mid)", res, err)
	res, err = idx.ListByStatus(ctx, StatusPending, nil)
	assertIndexKeys(t, "ListByStatus(mid)", res, err)
	res, err = idx.ListByTag(ctx, "k", "v3", nil)
	assertIndexKeys(t, "ListByTag(mid)", res, err)
	res, err = idx.ListByChecksum(ctx, checksumOf("mid"), nil)
	assertIndexKeys(t, "ListByChecksum(mid)", res, err)
	res, err = idx.ListByStore(ctx, "store-c", nil)
	assertIndexKeys(t, "ListByStore(mid)", res, err)
	res, err = idx.ListByEncryptionKey(ctx, "key-c", nil)
	assertIndexKeys(t, "ListByEncryptionKey(mid)", res, err)
	n, err := idx.CountByTenant(ctx, "tenant-c")
	assertIndexCount(t, "CountByTenant(mid)", n, err, 0)
}

// raceSetup returns a storage whose next Apply is preceded by the other
// writer's PutEntry of midUpdateIndexEntry, committed straight to the
// shared KV, and the racing KV under it.
func raceSetup(t *testing.T, b kvBackend, stored *CatalogEntry) (Storage, *racingKV) {
	t.Helper()
	ctx := context.Background()
	inner := b.newKV(t)
	rk := &racingKV{KV: inner}
	st := newStorageOver(t, rk)
	if stored != nil {
		if err := st.PutEntry(ctx, stored); err != nil {
			t.Fatalf("PutEntry(stored) error = %v", err)
		}
	}
	// The other writer is a second storage over the same KV, as a second
	// manager or node would be. It is not closed: st owns the KV.
	other := &kvStorage{kv: inner, indexManager: &indexManager{kv: inner, gate: newStoreGate()}, gate: newStoreGate()}
	rk.before = func() {
		if err := other.PutEntry(ctx, midUpdateIndexEntry()); err != nil {
			t.Errorf("other writer PutEntry() error = %v", err)
		}
	}
	return st, rk
}

func TestCatalogConcurrentReplace_PutEntryRebuildsOnConflict(t *testing.T) {
	ctx := context.Background()
	for _, b := range updateIndexBackends() {
		t.Run(b.name, func(t *testing.T) {
			st, rk := raceSetup(t, b, oldUpdateIndexEntry())
			if err := st.PutEntry(ctx, newUpdateIndexEntry()); err != nil {
				t.Fatalf("PutEntry(new) error = %v", err)
			}
			if rk.conflicts != 1 {
				t.Fatalf("conflicts = %d, want 1: the first commit must be refused", rk.conflicts)
			}
			assertOnlyNewIndexes(t, st.Indexes(), updateIndexKey)
			assertNoMidIndexes(t, st.Indexes())
		})
	}
}

func TestCatalogConcurrentReplace_PutEntryCreateRebuildsOnConflict(t *testing.T) {
	ctx := context.Background()
	for _, b := range updateIndexBackends() {
		t.Run(b.name, func(t *testing.T) {
			// The writer reads absence; the other writer then creates the key.
			st, rk := raceSetup(t, b, nil)
			if err := st.PutEntry(ctx, newUpdateIndexEntry()); err != nil {
				t.Fatalf("PutEntry(new) error = %v", err)
			}
			if rk.conflicts != 1 {
				t.Fatalf("conflicts = %d, want 1", rk.conflicts)
			}
			assertOnlyNewIndexes(t, st.Indexes(), updateIndexKey)
			assertNoMidIndexes(t, st.Indexes())
		})
	}
}

func TestCatalogConcurrentReplace_PutEntriesRebuildsOnConflict(t *testing.T) {
	ctx := context.Background()
	for _, b := range updateIndexBackends() {
		t.Run(b.name, func(t *testing.T) {
			st, rk := raceSetup(t, b, oldUpdateIndexEntry())
			other := updateIndexEntry("ns:docs/other.txt", "tenant-b", StatusArchived, "v2", "other", "store-b", "key-b")
			if err := st.PutEntries(ctx, []*CatalogEntry{other, newUpdateIndexEntry()}); err != nil {
				t.Fatalf("PutEntries() error = %v", err)
			}
			if rk.conflicts != 1 {
				t.Fatalf("conflicts = %d, want 1", rk.conflicts)
			}
			assertNoMidIndexes(t, st.Indexes())
			res, err := st.Indexes().ListByTenant(ctx, "tenant-a", nil)
			assertIndexKeys(t, "ListByTenant(old)", res, err)
			res, err = st.Indexes().ListByTenant(ctx, "tenant-b", nil)
			assertIndexKeys(t, "ListByTenant(new)", res, err, "ns:docs/other.txt", updateIndexKey)
			res, err = st.Indexes().ListByChecksum(ctx, checksumOf("new"), nil)
			assertIndexKeys(t, "ListByChecksum(new)", res, err, updateIndexKey)
		})
	}
}

func TestCatalogConcurrentReplace_DeleteEntryRebuildsOnConflict(t *testing.T) {
	ctx := context.Background()
	for _, b := range updateIndexBackends() {
		t.Run(b.name, func(t *testing.T) {
			st, rk := raceSetup(t, b, oldUpdateIndexEntry())
			if err := st.DeleteEntry(ctx, updateIndexKey); err != nil {
				t.Fatalf("DeleteEntry() error = %v", err)
			}
			if rk.conflicts != 1 {
				t.Fatalf("conflicts = %d, want 1", rk.conflicts)
			}
			if _, err := st.GetEntry(ctx, updateIndexKey); !IsNotFound(err) {
				t.Fatalf("GetEntry() after delete error = %v, want not found", err)
			}
			assertNoMidIndexes(t, st.Indexes())
			res, err := st.Indexes().ListByTenant(ctx, "tenant-a", nil)
			assertIndexKeys(t, "ListByTenant(old)", res, err)
		})
	}
}

// The removal returns the entry its committed transaction deleted: the other
// writer's, not the one the first, refused run read.
func TestCatalogConcurrentReplace_RemoveEntryReturnsTheEntryOfTheCommit(t *testing.T) {
	ctx := context.Background()
	for _, b := range updateIndexBackends() {
		t.Run(b.name, func(t *testing.T) {
			st, rk := raceSetup(t, b, oldUpdateIndexEntry())
			var atCommit *CatalogEntry
			write := rk.before
			rk.before = func() {
				write()
				var err error
				if atCommit, err = st.GetEntry(ctx, updateIndexKey); err != nil {
					t.Errorf("GetEntry() error = %v", err)
				}
			}
			removed, err := st.(entryRemover).RemoveEntry(ctx, updateIndexKey)
			if err != nil {
				t.Fatalf("RemoveEntry() error = %v", err)
			}
			if rk.conflicts != 1 {
				t.Fatalf("conflicts = %d, want 1", rk.conflicts)
			}
			if removed == nil || removed.TenantID != "tenant-c" || !reflect.DeepEqual(removed, atCommit) {
				t.Fatalf("RemoveEntry() = %+v, want the entry stored at the commit %+v", removed, atCommit)
			}
			if _, err := st.GetEntry(ctx, updateIndexKey); !IsNotFound(err) {
				t.Fatalf("GetEntry() after removal error = %v, want not found", err)
			}
			assertNoMidIndexes(t, st.Indexes())
		})
	}
}

// The removal returns nil for a key that is missing, and for one another
// writer deletes between the read and the commit.
func TestCatalogConcurrentReplace_RemoveEntryReturnsNilWhenNothingWasRemoved(t *testing.T) {
	ctx := context.Background()
	for _, b := range updateIndexBackends() {
		t.Run(b.name, func(t *testing.T) {
			inner := b.newKV(t)
			rk := &racingKV{KV: inner}
			st := newStorageOver(t, rk)
			removed, err := st.(entryRemover).RemoveEntry(ctx, updateIndexKey)
			if err != nil || removed != nil {
				t.Fatalf("RemoveEntry(missing) = %+v, %v, want nil, nil", removed, err)
			}
			if err := st.PutEntry(ctx, oldUpdateIndexEntry()); err != nil {
				t.Fatalf("PutEntry() error = %v", err)
			}
			other := &kvStorage{kv: inner, indexManager: &indexManager{kv: inner, gate: newStoreGate()}, gate: newStoreGate()}
			rk.before = func() {
				if err := other.DeleteEntry(ctx, updateIndexKey); err != nil {
					t.Errorf("other writer DeleteEntry() error = %v", err)
				}
			}
			removed, err = st.(entryRemover).RemoveEntry(ctx, updateIndexKey)
			if err != nil || removed != nil {
				t.Fatalf("RemoveEntry(deleted by another) = %+v, %v, want nil, nil", removed, err)
			}
			if rk.conflicts != 1 {
				t.Fatalf("conflicts = %d, want 1", rk.conflicts)
			}
		})
	}
}

func TestCatalogConcurrentReplace_DeleteEntriesRebuildsOnConflict(t *testing.T) {
	ctx := context.Background()
	for _, b := range updateIndexBackends() {
		t.Run(b.name, func(t *testing.T) {
			st, rk := raceSetup(t, b, oldUpdateIndexEntry())
			if err := st.DeleteEntries(ctx, []string{updateIndexKey, updateIndexKey}); err != nil {
				t.Fatalf("DeleteEntries() error = %v", err)
			}
			if rk.conflicts != 1 {
				t.Fatalf("conflicts = %d, want 1", rk.conflicts)
			}
			assertNoMidIndexes(t, st.Indexes())
			res, err := st.Indexes().ListByTenant(ctx, "tenant-a", nil)
			assertIndexKeys(t, "ListByTenant(old)", res, err)
		})
	}
}

// readHookKV runs after, once, straight after the first Get of key, so a
// second writer can commit between two reads of one storage write.
type readHookKV struct {
	KV
	key   []byte
	after func()
}

func (r *readHookKV) Get(ctx context.Context, key []byte) ([]byte, error) {
	v, err := r.KV.Get(ctx, key)
	if f := r.after; f != nil && bytes.Equal(key, r.key) {
		r.after = nil
		f()
	}
	return v, err
}

// TestCatalogConcurrentReplace_DeleteEntriesKeepsAbsentConditions: A and B
// are absent; DeleteEntries reads A, a concurrent PutEntries creates A and B
// together, and DeleteEntries then reads B. The delete must not commit with
// A gone from its conditions: the result is one serial order of the two
// batches (here put, then delete), never B deleted and A left behind.
func TestCatalogConcurrentReplace_DeleteEntriesKeepsAbsentConditions(t *testing.T) {
	ctx := context.Background()
	const keyA, keyB = "ns:docs/a.txt", "ns:docs/b.txt"
	objA, err := ParseKey(keyA)
	if err != nil {
		t.Fatalf("ParseKey() error = %v", err)
	}
	for _, b := range updateIndexBackends() {
		t.Run(b.name, func(t *testing.T) {
			inner := b.newKV(t)
			hk := &readHookKV{KV: inner, key: objA.CatalogKey()}
			st := newStorageOver(t, hk)
			other := &kvStorage{kv: inner, indexManager: &indexManager{kv: inner, gate: newStoreGate()}, gate: newStoreGate()}
			hk.after = func() {
				entries := []*CatalogEntry{
					updateIndexEntry(keyA, "tenant-a", StatusActive, "v1", "a", "store-a", "key-a"),
					updateIndexEntry(keyB, "tenant-a", StatusActive, "v1", "b", "store-a", "key-a"),
				}
				if err := other.PutEntries(ctx, entries); err != nil {
					t.Errorf("other writer PutEntries() error = %v", err)
				}
			}
			if err := st.DeleteEntries(ctx, []string{keyA, keyB}); err != nil {
				t.Fatalf("DeleteEntries() error = %v", err)
			}
			if hk.after != nil {
				t.Fatal("the concurrent PutEntries never ran")
			}
			for _, key := range []string{keyA, keyB} {
				if _, err := st.GetEntry(ctx, key); !IsNotFound(err) {
					t.Errorf("GetEntry(%s) error = %v, want not found", key, err)
				}
			}
			res, err := st.Indexes().ListByTenant(ctx, "tenant-a", nil)
			assertIndexKeys(t, "ListByTenant", res, err)
		})
	}
}

// TestCatalogKV_ConditionsGuardApply holds every KV to the conditions
// contract: a failed condition commits nothing and is a *KVConflictError.
func TestCatalogKV_ConditionsGuardApply(t *testing.T) {
	ctx := context.Background()
	for _, b := range updateIndexBackends() {
		t.Run(b.name, func(t *testing.T) {
			kv := b.newKV(t)
			seed := &KVBatch{}
			seed.Set([]byte("x"), []byte("v1"))
			if err := kv.Apply(ctx, seed); err != nil {
				t.Fatalf("Apply(seed) error = %v", err)
			}

			refused := []struct {
				name   string
				expect func(*KVBatch)
			}{
				{"value differs", func(b *KVBatch) { b.expectValue([]byte("x"), []byte("v0")) }},
				{"present, absence expected", func(b *KVBatch) { b.expectAbsent([]byte("x")) }},
				{"absent, value expected", func(b *KVBatch) { b.expectValue([]byte("missing"), []byte("v1")) }},
			}
			for _, tc := range refused {
				batch := &KVBatch{}
				tc.expect(batch)
				batch.Set([]byte("y"), []byte("w"))
				batch.Delete([]byte("x"))
				err := kv.Apply(ctx, batch)
				if !isKVConflict(err) {
					t.Fatalf("%s: Apply() error = %v, want *KVConflictError", tc.name, err)
				}
				if _, err := kv.Get(ctx, []byte("y")); !isKVKeyNotFound(err) {
					t.Fatalf("%s: y after refused Apply: error = %v, want not found", tc.name, err)
				}
				if got, err := kv.Get(ctx, []byte("x")); err != nil || string(got) != "v1" {
					t.Fatalf("%s: x after refused Apply = %q, %v, want v1", tc.name, got, err)
				}
			}

			// An expected empty value needs the key to exist: a missing
			// key does not hold it, a present empty one does.
			empty := &KVBatch{}
			empty.Set([]byte("e"), nil)
			if err := kv.Apply(ctx, empty); err != nil {
				t.Fatalf("Apply(empty value) error = %v", err)
			}
			for _, tc := range []struct {
				key  string
				want bool
			}{{"missing-empty", false}, {"e", true}} {
				batch := &KVBatch{}
				batch.expectValue([]byte(tc.key), nil)
				batch.Set([]byte("w-"+tc.key), []byte("w"))
				err := kv.Apply(ctx, batch)
				if tc.want && err != nil {
					t.Fatalf("expect empty on %s: Apply() error = %v", tc.key, err)
				}
				if !tc.want && !isKVConflict(err) {
					t.Fatalf("expect empty on %s: Apply() error = %v, want *KVConflictError", tc.key, err)
				}
				_, err = kv.Get(ctx, []byte("w-"+tc.key))
				if tc.want != (err == nil) {
					t.Fatalf("expect empty on %s: write landed = %v, want %v", tc.key, err == nil, tc.want)
				}
			}

			condOnly := &KVBatch{}
			condOnly.expectAbsent([]byte("x"))
			if err := kv.Apply(ctx, condOnly); !isKVConflict(err) {
				t.Fatalf("Apply(condition only, fails) error = %v, want *KVConflictError", err)
			}
			condOnly = &KVBatch{}
			condOnly.expectValue([]byte("x"), []byte("v1"))
			condOnly.expectAbsent([]byte("z"))
			if err := kv.Apply(ctx, condOnly); err != nil {
				t.Fatalf("Apply(condition only, holds) error = %v", err)
			}

			ok := &KVBatch{}
			ok.expectValue([]byte("x"), []byte("v1"))
			ok.expectAbsent([]byte("z"))
			ok.Set([]byte("x"), []byte("v2"))
			ok.Set([]byte("z"), []byte("z1"))
			if err := kv.Apply(ctx, ok); err != nil {
				t.Fatalf("Apply(conditions hold) error = %v", err)
			}
			if got, err := kv.Get(ctx, []byte("x")); err != nil || string(got) != "v2" {
				t.Fatalf("x = %q, %v, want v2", got, err)
			}
		})
	}
}

// TestQRDBKV_ApplySendsConditionsAsCompares checks the request shape: an
// expected value is a value compare, an expected absence a version-0
// compare, and a transaction that fails its compares is a conflict.
func TestQRDBKV_ApplySendsConditionsAsCompares(t *testing.T) {
	d := newQRDBDouble(t)
	d.succeeded = false
	kv := newTestQRDBKV(t, d)

	batch := &KVBatch{}
	batch.expectValue([]byte("cat:ns:a"), []byte("old"))
	batch.expectAbsent([]byte("cat:ns:b"))
	batch.Set([]byte("cat:ns:a"), []byte("new"))
	err := kv.Apply(context.Background(), batch)
	if !isKVConflict(err) {
		t.Fatalf("Apply() with failed compares error = %v, want *KVConflictError", err)
	}
	if len(d.txns) != 1 {
		t.Fatalf("transactions = %d, want 1", len(d.txns))
	}
	cmps := d.txns[0].Compares
	if len(cmps) != 2 {
		t.Fatalf("compares = %d, want 2", len(cmps))
	}
	if string(cmps[0].Key) != "__sys:catalog-unit/cat:ns:a" || cmps[0].Target != transport.CompareValue ||
		cmps[0].Result != transport.CompareEqual || string(cmps[0].Value) != "old" {
		t.Fatalf("compare[0] = %+v, want value of cat:ns:a equal old", cmps[0])
	}
	if string(cmps[1].Key) != "__sys:catalog-unit/cat:ns:b" || cmps[1].Target != transport.CompareVersion ||
		cmps[1].Result != transport.CompareEqual || cmps[1].Version != 0 {
		t.Fatalf("compare[1] = %+v, want version of cat:ns:b equal 0", cmps[1])
	}
}
