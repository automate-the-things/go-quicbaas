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
)

// updateIndexEntry builds an entry for key with the given tenant, status,
// tag value, checksum seed, store and encryption key.
func updateIndexEntry(key, tenant string, status EntryStatus, tagValue, seed, store, keyID string) *CatalogEntry {
	sum := sha256.Sum256([]byte(seed))
	entry := NewCatalogEntry(key, 1024, sum[:])
	entry.PrimaryStore = StoreLocation{Store: store, ObjectRef: "/data/" + key, Status: LocationStatusActive}
	entry.TenantID = tenant
	entry.Status = status
	entry.Tags = map[string]string{"k": tagValue}
	entry.Encryption = &ObjectEncryption{Enabled: true, KeyID: keyID, Algorithm: "AES-256-GCM"}
	return entry
}

// TestCatalogUpdateIndex runs every index-replacement case through
// Storage over the memory KV and over the go-qrdb adapter on both of
// go-qrdb's write paths (raft transaction and standalone batch). Each case
// checks the indexes straight after the write under test: no other batch
// is applied in between, so a write that left old rows behind fails here.
func TestCatalogUpdateIndex(t *testing.T) {
	cases := []struct {
		name string
		run  func(t *testing.T, st Storage)
	}{
		{"PutEntryReplacesIndexes", updateIndexCasePutEntryReplacesIndexes},
		{"PutEntrySameValuesKeepsIndexes", updateIndexCasePutEntrySameValuesKeepsIndexes},
		{"PutEntriesReplacesStoredIndexes", updateIndexCasePutEntriesReplacesStoredIndexes},
		{"PutEntriesSameKeyLastWins", updateIndexCasePutEntriesSameKeyLastWins},
		{"PutEntriesSameKeyOverStoredEntry", updateIndexCasePutEntriesSameKeyOverStoredEntry},
		{"PutEntriesRepeatedSameEntryKeepsIndexes", updateIndexCasePutEntriesRepeatedSameEntryKeepsIndexes},
		{"PutEntriesInterleavedSameKey", updateIndexCasePutEntriesInterleavedSameKey},
		{"ManagerUpdateReplacesIndexes", updateIndexCaseManagerUpdateReplacesIndexes},
		{"ManagerPutReplacesIndexes", updateIndexCaseManagerPutReplacesIndexes},
	}
	for _, b := range updateIndexBackends() {
		t.Run(b.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					tc.run(t, newStorageOver(t, b.newKV(t)))
				})
			}
		})
	}
}

func checksumOf(seed string) []byte {
	sum := sha256.Sum256([]byte(seed))
	return sum[:]
}

// assertIndexKeys checks that a listing returns exactly the wanted keys.
func assertIndexKeys(t *testing.T, what string, res *ListResult, err error, want ...string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: error = %v", what, err)
	}
	if len(res.Keys) != len(want) {
		t.Errorf("%s: got keys %v, want %v", what, res.Keys, want)
		return
	}
	for i, k := range want {
		if res.Keys[i] != k {
			t.Errorf("%s: got keys %v, want %v", what, res.Keys, want)
			return
		}
	}
}

func assertIndexCount(t *testing.T, what string, got int64, err error, want int64) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: error = %v", what, err)
	}
	if got != want {
		t.Errorf("%s: got %d, want %d", what, got, want)
	}
}

// assertOnlyNewIndexes checks that every index of the stored entry for key
// reflects the second write (tenant-b, archived, k=v2, checksum "new",
// store-b, key-b) and none of the first (tenant-a, active, k=v1, checksum
// "old", store-a, key-a).
func assertOnlyNewIndexes(t *testing.T, idx IndexManager, key string) {
	t.Helper()
	ctx := context.Background()

	res, err := idx.ListByTenant(ctx, "tenant-a", nil)
	assertIndexKeys(t, "ListByTenant(old)", res, err)
	res, err = idx.ListByStatus(ctx, StatusActive, nil)
	assertIndexKeys(t, "ListByStatus(old)", res, err)
	res, err = idx.ListByTag(ctx, "k", "v1", nil)
	assertIndexKeys(t, "ListByTag(old)", res, err)
	res, err = idx.ListByChecksum(ctx, checksumOf("old"), nil)
	assertIndexKeys(t, "ListByChecksum(old)", res, err)
	res, err = idx.ListByStore(ctx, "store-a", nil)
	assertIndexKeys(t, "ListByStore(old)", res, err)
	res, err = idx.ListByEncryptionKey(ctx, "key-a", nil)
	assertIndexKeys(t, "ListByEncryptionKey(old)", res, err)

	n, err := idx.CountByTenant(ctx, "tenant-a")
	assertIndexCount(t, "CountByTenant(old)", n, err, 0)
	n, err = idx.CountByStatus(ctx, StatusActive)
	assertIndexCount(t, "CountByStatus(old)", n, err, 0)
	n, err = idx.CountByStore(ctx, "store-a")
	assertIndexCount(t, "CountByStore(old)", n, err, 0)

	res, err = idx.ListByTenant(ctx, "tenant-b", nil)
	assertIndexKeys(t, "ListByTenant(new)", res, err, key)
	res, err = idx.ListByStatus(ctx, StatusArchived, nil)
	assertIndexKeys(t, "ListByStatus(new)", res, err, key)
	res, err = idx.ListByTag(ctx, "k", "v2", nil)
	assertIndexKeys(t, "ListByTag(new)", res, err, key)
	res, err = idx.ListByChecksum(ctx, checksumOf("new"), nil)
	assertIndexKeys(t, "ListByChecksum(new)", res, err, key)
	res, err = idx.ListByStore(ctx, "store-b", nil)
	assertIndexKeys(t, "ListByStore(new)", res, err, key)
	res, err = idx.ListByEncryptionKey(ctx, "key-b", nil)
	assertIndexKeys(t, "ListByEncryptionKey(new)", res, err, key)

	n, err = idx.CountByTenant(ctx, "tenant-b")
	assertIndexCount(t, "CountByTenant(new)", n, err, 1)
	n, err = idx.CountByStatus(ctx, StatusArchived)
	assertIndexCount(t, "CountByStatus(new)", n, err, 1)
	n, err = idx.CountByStore(ctx, "store-b")
	assertIndexCount(t, "CountByStore(new)", n, err, 1)
}

const updateIndexKey = "ns:docs/report.txt"

func oldUpdateIndexEntry() *CatalogEntry {
	return updateIndexEntry(updateIndexKey, "tenant-a", StatusActive, "v1", "old", "store-a", "key-a")
}

func newUpdateIndexEntry() *CatalogEntry {
	return updateIndexEntry(updateIndexKey, "tenant-b", StatusArchived, "v2", "new", "store-b", "key-b")
}

func updateIndexCasePutEntryReplacesIndexes(t *testing.T, st Storage) {
	ctx := context.Background()

	if err := st.PutEntry(ctx, oldUpdateIndexEntry()); err != nil {
		t.Fatalf("PutEntry(first) error = %v", err)
	}
	if err := st.PutEntry(ctx, newUpdateIndexEntry()); err != nil {
		t.Fatalf("PutEntry(second) error = %v", err)
	}
	assertOnlyNewIndexes(t, st.Indexes(), updateIndexKey)
}

func updateIndexCasePutEntrySameValuesKeepsIndexes(t *testing.T, st Storage) {
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		if err := st.PutEntry(ctx, newUpdateIndexEntry()); err != nil {
			t.Fatalf("PutEntry(%d) error = %v", i, err)
		}
	}
	res, err := st.Indexes().ListByTenant(ctx, "tenant-b", nil)
	assertIndexKeys(t, "ListByTenant", res, err, updateIndexKey)
	res, err = st.Indexes().ListByTag(ctx, "k", "v2", nil)
	assertIndexKeys(t, "ListByTag", res, err, updateIndexKey)
}

func updateIndexCasePutEntriesReplacesStoredIndexes(t *testing.T, st Storage) {
	ctx := context.Background()

	if err := st.PutEntries(ctx, []*CatalogEntry{oldUpdateIndexEntry()}); err != nil {
		t.Fatalf("PutEntries(first) error = %v", err)
	}
	if err := st.PutEntries(ctx, []*CatalogEntry{newUpdateIndexEntry()}); err != nil {
		t.Fatalf("PutEntries(second) error = %v", err)
	}
	assertOnlyNewIndexes(t, st.Indexes(), updateIndexKey)
}

func updateIndexCasePutEntriesSameKeyLastWins(t *testing.T, st Storage) {
	ctx := context.Background()

	batch := []*CatalogEntry{oldUpdateIndexEntry(), newUpdateIndexEntry()}
	if err := st.PutEntries(ctx, batch); err != nil {
		t.Fatalf("PutEntries() error = %v", err)
	}
	got, err := st.GetEntry(ctx, updateIndexKey)
	if err != nil {
		t.Fatalf("GetEntry() error = %v", err)
	}
	if got.TenantID != "tenant-b" {
		t.Errorf("stored tenant = %q, want %q", got.TenantID, "tenant-b")
	}
	assertOnlyNewIndexes(t, st.Indexes(), updateIndexKey)
}

func updateIndexCasePutEntriesSameKeyOverStoredEntry(t *testing.T, st Storage) {
	ctx := context.Background()

	stored := updateIndexEntry(updateIndexKey, "tenant-c", StatusPending, "v0", "older", "store-c", "key-c")
	if err := st.PutEntry(ctx, stored); err != nil {
		t.Fatalf("PutEntry() error = %v", err)
	}
	batch := []*CatalogEntry{oldUpdateIndexEntry(), newUpdateIndexEntry()}
	if err := st.PutEntries(ctx, batch); err != nil {
		t.Fatalf("PutEntries() error = %v", err)
	}
	assertOnlyNewIndexes(t, st.Indexes(), updateIndexKey)

	res, err := st.Indexes().ListByTenant(ctx, "tenant-c", nil)
	assertIndexKeys(t, "ListByTenant(stored)", res, err)
	res, err = st.Indexes().ListByTag(ctx, "k", "v0", nil)
	assertIndexKeys(t, "ListByTag(stored)", res, err)
}

func updateIndexCaseManagerUpdateReplacesIndexes(t *testing.T, st Storage) {
	mgr, err := NewCatalogManager(&ManagerConfig{Storage: st})
	if err != nil {
		t.Fatalf("NewCatalogManager() error = %v", err)
	}
	ctx := context.Background()

	if err := mgr.Put(ctx, oldUpdateIndexEntry()); err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	next := newUpdateIndexEntry()
	err = mgr.Update(ctx, updateIndexKey, func(e *CatalogEntry) error {
		e.TenantID = next.TenantID
		e.Status = next.Status
		e.Tags = next.Tags
		e.Checksum = next.Checksum
		e.PrimaryStore = next.PrimaryStore
		e.Encryption = next.Encryption
		return nil
	})
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	assertOnlyNewIndexes(t, st.Indexes(), updateIndexKey)
}

func updateIndexCaseManagerPutReplacesIndexes(t *testing.T, st Storage) {
	mgr, err := NewCatalogManager(&ManagerConfig{Storage: st})
	if err != nil {
		t.Fatalf("NewCatalogManager() error = %v", err)
	}
	ctx := context.Background()

	if err := mgr.Put(ctx, oldUpdateIndexEntry()); err != nil {
		t.Fatalf("Put(first) error = %v", err)
	}
	if err := mgr.Put(ctx, newUpdateIndexEntry()); err != nil {
		t.Fatalf("Put(second) error = %v", err)
	}
	assertOnlyNewIndexes(t, st.Indexes(), updateIndexKey)
}

// updateIndexCasePutEntriesRepeatedSameEntryKeepsIndexes writes the stored
// entry twice in one batch: the batch deletes and re-sets the same index
// keys, and the final rows must survive.
func updateIndexCasePutEntriesRepeatedSameEntryKeepsIndexes(t *testing.T, st Storage) {
	ctx := context.Background()

	if err := st.PutEntry(ctx, newUpdateIndexEntry()); err != nil {
		t.Fatalf("PutEntry() error = %v", err)
	}
	if err := st.PutEntries(ctx, []*CatalogEntry{newUpdateIndexEntry(), newUpdateIndexEntry()}); err != nil {
		t.Fatalf("PutEntries() error = %v", err)
	}
	assertOnlyNewIndexes(t, st.Indexes(), updateIndexKey)
}

// updateIndexCasePutEntriesInterleavedSameKey alternates two entries for one
// key over a stored entry: every intermediate entry's rows are set and then
// deleted in the same batch, and only the last entry's rows remain.
func updateIndexCasePutEntriesInterleavedSameKey(t *testing.T, st Storage) {
	ctx := context.Background()

	if err := st.PutEntry(ctx, oldUpdateIndexEntry()); err != nil {
		t.Fatalf("PutEntry() error = %v", err)
	}
	batch := []*CatalogEntry{newUpdateIndexEntry(), oldUpdateIndexEntry(), newUpdateIndexEntry()}
	if err := st.PutEntries(ctx, batch); err != nil {
		t.Fatalf("PutEntries() error = %v", err)
	}
	got, err := st.GetEntry(ctx, updateIndexKey)
	if err != nil {
		t.Fatalf("GetEntry() error = %v", err)
	}
	if got.TenantID != "tenant-b" {
		t.Errorf("stored tenant = %q, want %q", got.TenantID, "tenant-b")
	}
	assertOnlyNewIndexes(t, st.Indexes(), updateIndexKey)
}

// errInjectedGet is the read failure failingGetKV injects.
var errInjectedGet = errors.New("injected get failure")

// failingGetKV fails Get for one catalog key with errInjectedGet, an error
// other than key-not-found, and counts Apply calls.
type failingGetKV struct {
	KV
	failKey string
	applies int
}

func (f *failingGetKV) Get(ctx context.Context, key []byte) ([]byte, error) {
	if string(key) == f.failKey {
		return nil, errInjectedGet
	}
	return f.KV.Get(ctx, key)
}

func (f *failingGetKV) Apply(ctx context.Context, batch *KVBatch) error {
	f.applies++
	return f.KV.Apply(ctx, batch)
}

// newFailingGetStorage stores oldUpdateIndexEntry, then returns a storage
// over the same KV whose reads of failKey's catalog key fail.
func newFailingGetStorage(t *testing.T, failKey string) (Storage, *failingGetKV, Storage) {
	t.Helper()
	inner := NewMemoryKV()
	seed := newStorageOver(t, inner)
	if err := seed.PutEntry(context.Background(), oldUpdateIndexEntry()); err != nil {
		t.Fatalf("PutEntry(seed) error = %v", err)
	}
	objKey, err := ParseKey(failKey)
	if err != nil {
		t.Fatalf("ParseKey(%q) error = %v", failKey, err)
	}
	fk := &failingGetKV{KV: inner, failKey: string(objKey.CatalogKey())}
	st := &kvStorage{kv: fk, indexManager: &indexManager{kv: fk, gate: newStoreGate()}, gate: newStoreGate()}
	return st, fk, seed
}

// assertOldEntryUnchanged checks that the stored entry and its index rows
// are still oldUpdateIndexEntry's.
func assertOldEntryUnchanged(t *testing.T, st Storage) {
	t.Helper()
	ctx := context.Background()
	got, err := st.GetEntry(ctx, updateIndexKey)
	if err != nil {
		t.Fatalf("GetEntry() error = %v", err)
	}
	if got.TenantID != "tenant-a" {
		t.Errorf("stored tenant = %q, want tenant-a", got.TenantID)
	}
	res, err := st.Indexes().ListByTenant(ctx, "tenant-a", nil)
	assertIndexKeys(t, "ListByTenant(old)", res, err, updateIndexKey)
	res, err = st.Indexes().ListByTag(ctx, "k", "v1", nil)
	assertIndexKeys(t, "ListByTag(old)", res, err, updateIndexKey)
	res, err = st.Indexes().ListByTenant(ctx, "tenant-b", nil)
	assertIndexKeys(t, "ListByTenant(new)", res, err)
}

// TestCatalogUpdateIndex_PutEntryReadErrorFailsWrite: a read error other
// than not found is never taken for absence. PutEntry returns it and
// commits nothing, so no replacement lands without its old rows deleted.
func TestCatalogUpdateIndex_PutEntryReadErrorFailsWrite(t *testing.T) {
	st, fk, seed := newFailingGetStorage(t, updateIndexKey)

	err := st.PutEntry(context.Background(), newUpdateIndexEntry())
	if !errors.Is(err, errInjectedGet) {
		t.Fatalf("PutEntry() error = %v, want the injected read error", err)
	}
	if fk.applies != 0 {
		t.Fatalf("Apply called %d times, want 0", fk.applies)
	}
	assertOldEntryUnchanged(t, seed)
}

// TestCatalogUpdateIndex_PutEntriesReadErrorFailsWholeBatch fails the read
// of a later entry's key: PutEntries returns the error without calling
// Apply, so the entries queued before it are not written either.
func TestCatalogUpdateIndex_PutEntriesReadErrorFailsWholeBatch(t *testing.T) {
	const laterKey = "ns:docs/later.txt"
	st, fk, seed := newFailingGetStorage(t, laterKey)

	later := updateIndexEntry(laterKey, "tenant-b", StatusArchived, "v2", "later", "store-b", "key-b")
	err := st.PutEntries(context.Background(), []*CatalogEntry{newUpdateIndexEntry(), later})
	if !errors.Is(err, errInjectedGet) {
		t.Fatalf("PutEntries() error = %v, want the injected read error", err)
	}
	if fk.applies != 0 {
		t.Fatalf("Apply called %d times, want 0", fk.applies)
	}
	assertOldEntryUnchanged(t, seed)
	if _, err := seed.GetEntry(context.Background(), laterKey); !IsNotFound(err) {
		t.Fatalf("GetEntry(later) error = %v, want not found", err)
	}
}
