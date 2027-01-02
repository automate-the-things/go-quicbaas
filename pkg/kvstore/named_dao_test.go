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

package kvstore

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbstorage "github.com/jeremyhahn/go-qrdb/sdk/go/storage"
)

// namedPageSize is a page size the listing tests store more records than.
const namedPageSize = 100

// label is the entity the NamedDAO tests store.
type label struct {
	ID   uint64 `json:"id"`
	Name string `json:"name"`
	Text string `json:"text"`
}

func (l *label) EntityID() uint64      { return l.ID }
func (l *label) SetEntityID(id uint64) { l.ID = id }
func (l *label) RecordName() string    { return l.Name }

func openLabels(t *testing.T) (*NamedDAO[*label], qrdbsdk.KVStore) {
	t.Helper()
	store := qrdbsdk.NewMemoryKVStore()
	d, err := NewNamedDAO(store, "labels", func() *label { return &label{} })
	if err != nil {
		t.Fatalf("NewNamedDAO: %v", err)
	}
	return d, store
}

// TestNamedDAO_PutReplacesGetFindsDeleteRemoves: one name has one record.
func TestNamedDAO_PutReplacesGetFindsDeleteRemoves(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, _ := openLabels(t)
	for _, text := range []string{"first", "second"} {
		if err := d.Put(ctx, &label{Name: "a", Text: text}); err != nil {
			t.Fatalf("Put %s: %v", text, err)
		}
	}
	got, found, err := d.Get(ctx, "a")
	if err != nil || !found || got.Text != "second" {
		t.Fatalf("Get = %+v, %v, %v; want the replacement", got, found, err)
	}
	all, err := d.List(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("List = %d records, %v; want 1", len(all), err)
	}
	for range 2 { // the second delete finds nothing and is not an error
		if err := d.Delete(ctx, "a"); err != nil {
			t.Fatalf("Delete: %v", err)
		}
	}
	if _, found, err := d.Get(ctx, "a"); found || err != nil {
		t.Fatalf("Get after Delete = %v, %v; want absent", found, err)
	}
}

// TestNamedDAO_RefusesAnotherNamesSlot: a record whose ID slot is held by
// another name is neither overwritten, returned nor deleted.
func TestNamedDAO_RefusesAnotherNamesSlot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, _ := openLabels(t)
	if err := d.dao.Save(ctx, &label{ID: nameID("mine"), Name: "theirs", Text: "kept"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := d.Put(ctx, &label{Name: "mine"}); !errors.Is(err, ErrNameCollision) {
		t.Fatalf("Put = %v, want ErrNameCollision", err)
	}
	if created, err := d.Create(ctx, &label{Name: "mine"}); created || !errors.Is(err, ErrNameCollision) {
		t.Fatalf("Create = %v, %v; want ErrNameCollision", created, err)
	}
	if _, found, err := d.Get(ctx, "mine"); found || err != nil {
		t.Fatalf("Get = %v, %v; want absent", found, err)
	}
	if err := d.Delete(ctx, "mine"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	held, err := d.dao.Get(ctx, nameID("mine"))
	if err != nil || held.Text != "kept" {
		t.Fatalf("held record = %+v, %v; want it untouched", held, err)
	}
}

// TestNamedDAO_CreateKeepsTheFirst: a second create stores nothing.
func TestNamedDAO_CreateKeepsTheFirst(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, _ := openLabels(t)
	if created, err := d.Create(ctx, &label{Name: "a", Text: "first"}); err != nil || !created {
		t.Fatalf("Create = %v, %v; want stored", created, err)
	}
	if created, err := d.Create(ctx, &label{Name: "a", Text: "second"}); err != nil || created {
		t.Fatalf("second Create = %v, %v; want refused", created, err)
	}
	if got, _, err := d.Get(ctx, "a"); err != nil || got.Text != "first" {
		t.Fatalf("Get = %+v, %v; want the first record", got, err)
	}
}

// TestNamedDAO_ListReadsEveryPage: a listing longer than one page is whole.
func TestNamedDAO_ListReadsEveryPage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, _ := openLabels(t)
	const count = namedPageSize*2 + 1
	for i := range count {
		if err := d.Put(ctx, &label{Name: fmt.Sprintf("n%d", i)}); err != nil {
			t.Fatalf("Put: %v", err)
		}
	}
	all, err := d.List(ctx)
	if err != nil || len(all) != count {
		t.Fatalf("List = %d records, %v; want %d", len(all), err, count)
	}
}

// cappedDAO never gives a page of more than ten records, whatever page size
// it is asked for, and fails a caller that keeps asking.
type cappedDAO struct {
	qrdbsdk.GenericDAO[*label]
	pages int
}

func (c *cappedDAO) Page(ctx context.Context, q qrdbsdk.PageQuery) (qrdbsdk.PageResult[*label], error) {
	if c.pages++; c.pages > 10 {
		return qrdbsdk.PageResult[*label]{}, errors.New("the listing does not end")
	}
	q.PageSize = min(q.PageSize, 10)
	return c.GenericDAO.Page(ctx, q)
}

// TestNamedDAO_ListEndsWhenPagesAreCapped: a DAO that caps its pages still
// gives the whole list.
func TestNamedDAO_ListEndsWhenPagesAreCapped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, _ := openLabels(t)
	d.dao = &cappedDAO{GenericDAO: d.dao}
	const count = 25
	for i := range count {
		if err := d.Put(ctx, &label{Name: fmt.Sprintf("n%d", i)}); err != nil {
			t.Fatalf("Put: %v", err)
		}
	}
	all, err := d.List(ctx)
	if err != nil || len(all) != count {
		t.Fatalf("List = %d records, %v; want %d", len(all), err, count)
	}
}

// TestNamedDAO_UndecodableRecordIsReported: a damaged record is an error on
// Get and on List, and List still returns the readable ones.
func TestNamedDAO_UndecodableRecordIsReported(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, store := openLabels(t)
	if err := d.Put(ctx, &label{Name: "bad"}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	keys, err := store.List(ctx, "")
	if err != nil || len(keys) != 1 {
		t.Fatalf("keys = %v, %v; want one", keys, err)
	}
	if err := store.Put(ctx, keys[0], []byte("{not json")); err != nil {
		t.Fatalf("damage: %v", err)
	}
	if err := d.Put(ctx, &label{Name: "good"}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if _, found, err := d.Get(ctx, "bad"); found || err == nil {
		t.Fatalf("Get = %v, %v; want an error", found, err)
	}
	all, err := d.List(ctx)
	if !errors.Is(err, ErrRecordsUnreadable) {
		t.Fatalf("List error = %v, want ErrRecordsUnreadable", err)
	}
	if len(all) != 1 || all[0].Name != "good" {
		t.Fatalf("List = %+v, want the readable record", all)
	}
}

// TestNamedDAO_ConcurrentPutAndDelete: writers of one name never fail.
func TestNamedDAO_ConcurrentPutAndDelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, _ := openLabels(t)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			if err := d.Put(ctx, &label{Name: "a", Text: fmt.Sprint(i)}); err != nil {
				t.Errorf("Put: %v", err)
			}
			if err := d.Delete(ctx, "a"); err != nil {
				t.Errorf("Delete: %v", err)
			}
		})
	}
	wg.Wait()
	if all, err := d.List(ctx); err != nil || len(all) != 0 {
		t.Fatalf("List = %d records, %v; want none", len(all), err)
	}
}

// TestNamedDAO_CancelledContextIsAnError: no operation reports success or
// "absent" when the store refused it.
func TestNamedDAO_CancelledContextIsAnError(t *testing.T) {
	t.Parallel()
	stg, err := qrdbstorage.NewFileStorage(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStorage: %v", err)
	}
	t.Cleanup(func() { _ = stg.Close() })
	d, err := NewNamedDAO(NewEntityStore(stg), "labels", func() *label { return &label{} })
	if err != nil {
		t.Fatalf("NewNamedDAO: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := d.Put(ctx, &label{Name: "a"}); !errors.Is(err, context.Canceled) {
		t.Errorf("Put = %v, want context.Canceled", err)
	}
	if _, _, err := d.Get(ctx, "a"); !errors.Is(err, context.Canceled) {
		t.Errorf("Get = %v, want context.Canceled", err)
	}
	if err := d.Delete(ctx, "a"); !errors.Is(err, context.Canceled) {
		t.Errorf("Delete = %v, want context.Canceled", err)
	}
	if _, err := d.List(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("List = %v, want context.Canceled", err)
	}
}
