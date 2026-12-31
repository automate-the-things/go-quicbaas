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

package sdlc

import (
	"context"
	"errors"
	"strconv"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

const (
	mergeRecordNumber = 41
	mergeRecordBranch = "feature/records"
	mergeRecordHead   = "aaa"
	mergeRecordNewer  = "bbb"
)

// racingMergeKV runs one write just after the next read of a key, so a test
// can place it between the read and the guarded write of an operation.
type racingMergeKV struct {
	qrdbsdk.AtomicKVStore
	between func()
}

func (k *racingMergeKV) Get(ctx context.Context, key string) ([]byte, error) {
	value, err := k.AtomicKVStore.Get(ctx, key)
	if between := k.between; between != nil {
		k.between = nil
		between()
	}
	return value, err
}

func (k *racingMergeKV) afterNextRead(write func()) { k.between = write }

// racingMergeStore is a store whose test tenant lives on a racingMergeKV.
func racingMergeStore(t *testing.T) (*Store, *racingMergeKV) {
	t.Helper()
	kv := &racingMergeKV{AtomicKVStore: qrdbsdk.NewMemoryKVStore()}
	resolver := newMemoryResolver()
	resolver.stores[testTenant] = kv
	store, err := NewStore(resolver)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return store, kv
}

func newMergeRecord(projectID string, number int, head string) *MergeRecord {
	return &MergeRecord{ProjectID: projectID, Number: number, Head: head, Branch: mergeRecordBranch}
}

// saveMergeRecord saves an armed merge that must be accepted.
func saveMergeRecord(t *testing.T, store *Store, tenantID string, record *MergeRecord) *MergeRecord {
	t.Helper()
	if err := store.SaveArmedMerge(context.Background(), tenantID, record); err != nil {
		t.Fatalf("SaveArmedMerge(%s, %s#%d): %v", tenantID, record.ProjectID, record.Number, err)
	}
	return record
}

// wantArmed checks the pull request is armed on head; a blank head means it
// is not armed.
func wantArmed(t *testing.T, store *Store, tenantID, projectID string, number int, head string) {
	t.Helper()
	got, ok, err := store.ArmedMerge(context.Background(), tenantID, projectID, number)
	if err != nil {
		t.Fatalf("ArmedMerge(%s, %s#%d): %v", tenantID, projectID, number, err)
	}
	want := ArmedMerge{}
	if head != "" {
		want = ArmedMerge{Number: number, Head: head}
	}
	if ok != (head != "") || got != want {
		t.Fatalf("ArmedMerge(%s, %s#%d) = %+v, %v, want %+v, %v", tenantID, projectID, number, got, ok, want, head != "")
	}
}

// listMergeRecords lists a project whose listing must succeed.
func listMergeRecords(t *testing.T, store *Store, tenantID, projectID string) []*MergeRecord {
	t.Helper()
	records, err := store.ListMergeRecords(context.Background(), tenantID, projectID)
	if err != nil {
		t.Fatalf("ListMergeRecords(%s, %s): %v", tenantID, projectID, err)
	}
	return records
}

// oneMergeRecord returns the only record of a project.
func oneMergeRecord(t *testing.T, store *Store, tenantID, projectID string) *MergeRecord {
	t.Helper()
	records := listMergeRecords(t, store, tenantID, projectID)
	if len(records) != 1 {
		t.Fatalf("ListMergeRecords(%s, %s) = %d records, want 1", tenantID, projectID, len(records))
	}
	return records[0]
}

// TestStore_ArmedMerge_SaveReadForget: a saved arming reads back, is saved
// again over itself on a new head, and reads as not armed once forgotten. A
// record or an address that names nothing is refused.
func TestStore_ArmedMerge_SaveReadForget(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	var _ ArmedMergeRecords = store

	wantArmed(t, store, testTenant, testProject, mergeRecordNumber, "")
	record := saveMergeRecord(t, store, testTenant, newMergeRecord(testProject, mergeRecordNumber, mergeRecordHead))
	if record.Version != 1 || !record.Armed || record.CreatedAt.IsZero() || !record.UpdatedAt.Equal(record.CreatedAt) {
		t.Fatalf("saved record = %+v, want it armed at version 1 with its stamps", record)
	}
	wantArmed(t, store, testTenant, testProject, mergeRecordNumber, mergeRecordHead)
	wantArmed(t, store, testTenant, testProject, mergeRecordNumber+1, "")

	created := record.CreatedAt
	record.Head = mergeRecordNewer
	saveMergeRecord(t, store, testTenant, record)
	if record.Version != 2 || !record.CreatedAt.Equal(created) {
		t.Fatalf("record saved again = %+v, want version 2, created %s", record, created)
	}
	wantArmed(t, store, testTenant, testProject, mergeRecordNumber, mergeRecordNewer)

	if err := store.ForgetArmedMerge(ctx, testTenant, testProject, ArmedMerge{Number: mergeRecordNumber, Head: mergeRecordNewer}); err != nil {
		t.Fatalf("ForgetArmedMerge: %v", err)
	}
	wantArmed(t, store, testTenant, testProject, mergeRecordNumber, "")
	for _, again := range []int{mergeRecordNumber, mergeRecordNumber + 1} {
		if err := store.ForgetArmedMerge(ctx, testTenant, testProject, ArmedMerge{Number: again, Head: mergeRecordNewer}); err != nil {
			t.Fatalf("ForgetArmedMerge of #%d, which is not armed: %v", again, err)
		}
	}

	for name, bad := range map[string]*MergeRecord{
		"nil":          nil,
		"no number":    newMergeRecord(testProject, 0, mergeRecordHead),
		"no head":      newMergeRecord(testProject, mergeRecordNumber, " "),
		"no branch":    {ProjectID: testProject, Number: mergeRecordNumber, Head: mergeRecordHead},
		"no project":   newMergeRecord("", mergeRecordNumber, mergeRecordHead),
		"project path": newMergeRecord("a/b", mergeRecordNumber, mergeRecordHead),
	} {
		err := store.SaveArmedMerge(ctx, testTenant, bad)
		if !errors.Is(err, ErrInvalidInput) && !errors.Is(err, ErrInvalidKeySegment) {
			t.Fatalf("save with %s: err = %v, want it refused", name, err)
		}
	}
	if _, _, err := store.ArmedMerge(ctx, testTenant, "", mergeRecordNumber); !errors.Is(err, ErrInvalidKeySegment) {
		t.Fatalf("read with no project: err = %v, want ErrInvalidKeySegment", err)
	}
	if err := store.ForgetArmedMerge(ctx, testTenant, "", ArmedMerge{Number: mergeRecordNumber}); !errors.Is(err, ErrInvalidKeySegment) {
		t.Fatalf("forget with no project: err = %v, want ErrInvalidKeySegment", err)
	}
	if _, err := store.ListMergeRecords(ctx, testTenant, ""); !errors.Is(err, ErrInvalidKeySegment) {
		t.Fatalf("list with no project: err = %v, want ErrInvalidKeySegment", err)
	}
}

// TestStore_ForgetArmedMerge_KeepsANewerHead: a pull request armed on
// another head stays armed when the older arming is forgotten, also when the
// new arming lands after the forget read the record.
func TestStore_ForgetArmedMerge_KeepsANewerHead(t *testing.T) {
	ctx := context.Background()
	old := ArmedMerge{Number: mergeRecordNumber, Head: mergeRecordHead}

	t.Run("armed before the forget", func(t *testing.T) {
		store := newTestStore(t)
		record := saveMergeRecord(t, store, testTenant, newMergeRecord(testProject, mergeRecordNumber, mergeRecordHead))
		record.Head = mergeRecordNewer
		saveMergeRecord(t, store, testTenant, record)
		if err := store.ForgetArmedMerge(ctx, testTenant, testProject, old); err != nil {
			t.Fatalf("ForgetArmedMerge: %v", err)
		}
		wantArmed(t, store, testTenant, testProject, mergeRecordNumber, mergeRecordNewer)
		if held := oneMergeRecord(t, store, testTenant, testProject); held.Version != record.Version {
			t.Fatalf("held version = %d, want %d: the forget wrote the record", held.Version, record.Version)
		}
	})

	t.Run("armed inside the forget", func(t *testing.T) {
		store, kv := racingMergeStore(t)
		record := saveMergeRecord(t, store, testTenant, newMergeRecord(testProject, mergeRecordNumber, mergeRecordHead))
		record.Head = mergeRecordNewer
		interleaved := false
		kv.afterNextRead(func() {
			interleaved = true
			saveMergeRecord(t, store, testTenant, record)
		})
		if err := store.ForgetArmedMerge(ctx, testTenant, testProject, old); err != nil {
			t.Fatalf("ForgetArmedMerge: %v", err)
		}
		if !interleaved {
			t.Fatal("the forget did not read the record")
		}
		wantArmed(t, store, testTenant, testProject, mergeRecordNumber, mergeRecordNewer)
	})
}

// TestStore_ForgetArmedMerge_KeepsTheRecordForTheAfterMergeStep: a forgotten
// arming stays listed with its head and branch until the after-merge step
// deletes it, and a delete never removes a record written since it was read.
func TestStore_ForgetArmedMerge_KeepsTheRecordForTheAfterMergeStep(t *testing.T) {
	ctx := context.Background()
	store, kv := racingMergeStore(t)
	saveMergeRecord(t, store, testTenant, newMergeRecord(testProject, mergeRecordNumber, mergeRecordHead))
	if err := store.ForgetArmedMerge(ctx, testTenant, testProject, ArmedMerge{Number: mergeRecordNumber, Head: mergeRecordHead}); err != nil {
		t.Fatalf("ForgetArmedMerge: %v", err)
	}
	held := oneMergeRecord(t, store, testTenant, testProject)
	if held.Armed || held.Number != mergeRecordNumber || held.Head != mergeRecordHead ||
		held.Branch != mergeRecordBranch || held.ProjectID != testProject || held.Version != 2 || held.ID == 0 {
		t.Fatalf("record after the forget = %+v, want it unarmed at version 2 with its head and branch", held)
	}

	// The pull request is armed again, first before the delete and then
	// between its read and its write: the record read earlier is stale.
	again := *held
	saveMergeRecord(t, store, testTenant, &again)
	if err := store.DeleteMergeRecord(ctx, testTenant, held); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("delete of a stale record: err = %v, want ErrVersionConflict", err)
	}
	current := again
	kv.afterNextRead(func() { saveMergeRecord(t, store, testTenant, &again) })
	if err := store.DeleteMergeRecord(ctx, testTenant, &current); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("delete over a record armed since: err = %v, want ErrVersionConflict", err)
	}
	wantArmed(t, store, testTenant, testProject, mergeRecordNumber, mergeRecordHead)

	for _, pass := range []string{"first", "second"} {
		if err := store.DeleteMergeRecord(ctx, testTenant, &again); err != nil {
			t.Fatalf("%s delete: %v", pass, err)
		}
		if left := listMergeRecords(t, store, testTenant, testProject); len(left) != 0 {
			t.Fatalf("after the %s delete: %d records, want none", pass, len(left))
		}
	}
	if err := store.DeleteMergeRecord(ctx, testTenant, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("delete of nil: err = %v, want ErrInvalidInput", err)
	}
}

// TestStore_ListMergeRecords_OneProjectOnly: a list holds every record of the
// project, past one page of a listing, by pull request number, and none of
// another project's.
func TestStore_ListMergeRecords_OneProjectOnly(t *testing.T) {
	const other = "proj-2"
	store := newTestStore(t)
	total := listPageSize + 7
	for number := total; number >= 1; number-- {
		saveMergeRecord(t, store, testTenant, newMergeRecord(testProject, number, "head-"+strconv.Itoa(number)))
	}
	for _, number := range []int{1, total + 1} {
		saveMergeRecord(t, store, testTenant, newMergeRecord(other, number, mergeRecordNewer))
	}

	records := listMergeRecords(t, store, testTenant, testProject)
	if len(records) != total {
		t.Fatalf("listed %d records, want %d", len(records), total)
	}
	for i, record := range records {
		if record.ProjectID != testProject || record.Number != i+1 || record.Head != "head-"+strconv.Itoa(i+1) || !record.Armed || record.ID == 0 {
			t.Fatalf("record %d = %+v, want pull request %d of %s", i, record, i+1, testProject)
		}
	}
	if records := listMergeRecords(t, store, testTenant, other); len(records) != 2 || records[0].Number != 1 || records[1].Number != total+1 {
		t.Fatalf("the other project lists %d records, want its own two", len(records))
	}
	if records := listMergeRecords(t, store, testTenant, "proj-3"); len(records) != 0 {
		t.Fatalf("a project with no record lists %d", len(records))
	}
}

// TestStore_ArmedMerge_TenantsAreApart: two tenants hold the same project and
// pull request number, and no operation of one reaches the other's record.
func TestStore_ArmedMerge_TenantsAreApart(t *testing.T) {
	const otherTenant = "tenant-b"
	ctx := context.Background()
	store := newTestStore(t)

	mine := saveMergeRecord(t, store, testTenant, newMergeRecord(testProject, mergeRecordNumber, mergeRecordHead))
	wantArmed(t, store, otherTenant, testProject, mergeRecordNumber, "")
	if records := listMergeRecords(t, store, otherTenant, testProject); len(records) != 0 {
		t.Fatalf("the other tenant lists %d records, want none", len(records))
	}

	// At version 0: the slot of the other tenant is empty.
	saveMergeRecord(t, store, otherTenant, newMergeRecord(testProject, mergeRecordNumber, mergeRecordNewer))
	wantArmed(t, store, testTenant, testProject, mergeRecordNumber, mergeRecordHead)
	wantArmed(t, store, otherTenant, testProject, mergeRecordNumber, mergeRecordNewer)
	if head := oneMergeRecord(t, store, testTenant, testProject).Head; head != mergeRecordHead {
		t.Fatalf("%s lists head %q, want %q", testTenant, head, mergeRecordHead)
	}
	if head := oneMergeRecord(t, store, otherTenant, testProject).Head; head != mergeRecordNewer {
		t.Fatalf("%s lists head %q, want %q", otherTenant, head, mergeRecordNewer)
	}

	if err := store.ForgetArmedMerge(ctx, otherTenant, testProject, ArmedMerge{Number: mergeRecordNumber, Head: mergeRecordNewer}); err != nil {
		t.Fatalf("ForgetArmedMerge: %v", err)
	}
	wantArmed(t, store, otherTenant, testProject, mergeRecordNumber, "")
	wantArmed(t, store, testTenant, testProject, mergeRecordNumber, mergeRecordHead)

	if err := store.DeleteMergeRecord(ctx, testTenant, mine); err != nil {
		t.Fatalf("DeleteMergeRecord: %v", err)
	}
	if records := listMergeRecords(t, store, testTenant, testProject); len(records) != 0 {
		t.Fatalf("%s lists %d records after its delete, want none", testTenant, len(records))
	}
	oneMergeRecord(t, store, otherTenant, testProject)
}

// TestStore_SaveArmedMerge_VersionConflict: a save at a version other than
// the stored one is refused and changes nothing, also when the other save
// lands between its read and its write.
func TestStore_SaveArmedMerge_VersionConflict(t *testing.T) {
	ctx := context.Background()
	store, kv := racingMergeStore(t)
	refused := func(name string, record *MergeRecord) {
		t.Helper()
		before := *record
		err := store.SaveArmedMerge(ctx, testTenant, record)
		var conflict *VersionConflictError
		if !errors.As(err, &conflict) || !errors.Is(err, ErrVersionConflict) {
			t.Fatalf("%s: err = %v, want *VersionConflictError", name, err)
		}
		if conflict.TenantID != testTenant || conflict.Expected != before.Version || *record != before {
			t.Fatalf("%s: conflict = %+v, record = %+v, want the record as given", name, conflict, record)
		}
	}

	absent := newMergeRecord(testProject, mergeRecordNumber, mergeRecordHead)
	absent.Version = 3
	refused("an edit of a record that is gone", absent)

	record := saveMergeRecord(t, store, testTenant, newMergeRecord(testProject, mergeRecordNumber, mergeRecordHead))
	refused("a second create", newMergeRecord(testProject, mergeRecordNumber, mergeRecordNewer))

	stale := *record
	saveMergeRecord(t, store, testTenant, record)
	stale.Head = mergeRecordNewer
	refused("a stale version", &stale)
	wantArmed(t, store, testTenant, testProject, mergeRecordNumber, mergeRecordHead)

	slow := *record
	slow.Head = mergeRecordNewer
	kv.afterNextRead(func() { saveMergeRecord(t, store, testTenant, record) })
	refused("a save that lost the race", &slow)
	wantArmed(t, store, testTenant, testProject, mergeRecordNumber, mergeRecordHead)
}
