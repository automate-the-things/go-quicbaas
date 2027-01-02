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
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The tests in this file run two storages over one KV. They stand for two
// nodes that update one catalog entry through the replicated store they
// share: each storage reads, decides and commits on its own, and only the
// store's conditions keep their writes apart. What they do not stand for is
// the network between nodes: both storages share one store in one process,
// so replication delay, lost messages and partitions are not in the test.

// otherStorageOver returns a second storage over kv, as a second node over
// the shared store would be. It is not closed: the first storage owns kv.
func otherStorageOver(kv KV) *kvStorage {
	return &kvStorage{kv: kv, indexManager: &indexManager{kv: kv, gate: newStoreGate()}, gate: newStoreGate()}
}

// addTag returns an UpdateEntry function that sets tag k to v.
func addTag(k, v string) func(*CatalogEntry) error {
	return func(e *CatalogEntry) error {
		if e.Tags == nil {
			e.Tags = map[string]string{}
		}
		e.Tags[k] = v
		return nil
	}
}

// TestCatalogConcurrentUpdate_UpdateEntryRerunsOnConflict: storage A's
// UpdateEntry adds tag a; between its read and its commit, storage B over
// the same KV adds tag b with UpdateEntry. A's first commit must be refused
// and its function must run again on B's entry, so neither tag is lost.
func TestCatalogConcurrentUpdate_UpdateEntryRerunsOnConflict(t *testing.T) {
	ctx := context.Background()
	for _, b := range updateIndexBackends() {
		t.Run(b.name, func(t *testing.T) {
			inner := b.newKV(t)
			rk := &racingKV{KV: inner}
			stA := newStorageOver(t, rk)
			if err := stA.PutEntry(ctx, oldUpdateIndexEntry()); err != nil {
				t.Fatalf("PutEntry() error = %v", err)
			}
			start, err := stA.GetEntry(ctx, updateIndexKey)
			if err != nil {
				t.Fatalf("GetEntry(start) error = %v", err)
			}
			stB := otherStorageOver(inner)
			rk.before = func() {
				if err := stB.UpdateEntry(ctx, updateIndexKey, addTag("b", "1")); err != nil {
					t.Errorf("storage B UpdateEntry() error = %v", err)
				}
			}

			runsA := 0
			fnA := addTag("a", "1")
			err = stA.(*kvStorage).UpdateEntry(ctx, updateIndexKey, func(e *CatalogEntry) error {
				runsA++
				return fnA(e)
			})
			if err != nil {
				t.Fatalf("storage A UpdateEntry() error = %v", err)
			}
			if rk.before != nil {
				t.Fatal("storage B's update never ran")
			}
			if runsA != 2 {
				t.Errorf("A's function ran %d times, want 2: once before the conflict, once after", runsA)
			}
			if rk.conflicts != 1 {
				t.Errorf("conflicts = %d, want 1: A's first commit must be refused", rk.conflicts)
			}

			got, err := stA.GetEntry(ctx, updateIndexKey)
			if err != nil {
				t.Fatalf("GetEntry() error = %v", err)
			}
			if got.Tags["a"] != "1" || got.Tags["b"] != "1" || got.Tags["k"] != "v1" {
				t.Errorf("tags = %v, want a=1, b=1 and k=v1", got.Tags)
			}
			if got.Version != start.Version+2 {
				t.Errorf("version = %d, want %d (start %d plus two updates)", got.Version, start.Version+2, start.Version)
			}
			for _, tag := range []string{"a", "b"} {
				res, err := stA.Indexes().ListByTag(ctx, tag, "1", nil)
				assertIndexKeys(t, "ListByTag("+tag+")", res, err, updateIndexKey)
			}
			res, err := stA.Indexes().ListByTag(ctx, "k", "v1", nil)
			assertIndexKeys(t, "ListByTag(k)", res, err, updateIndexKey)
		})
	}
}

// conflictCountingKV counts, safely across goroutines, the applies the
// store refused on a failed condition.
type conflictCountingKV struct {
	KV
	conflicts atomic.Int64
}

func (c *conflictCountingKV) Apply(ctx context.Context, batch *KVBatch) error {
	err := c.KV.Apply(ctx, batch)
	if isKVConflict(err) {
		c.conflicts.Add(1)
	}
	return err
}

// TestCatalogConcurrentUpdate_NoLostUpdates: two storages over one KV run a
// few goroutines each; every goroutine adds its own tags to one entry with
// UpdateEntry. Every update that returned nil must be in the final entry and
// the version must rise by exactly the number of those updates. An update
// may only fail with the conflict error commitConditional returns when its
// attempts are used up; such an update counts as not applied.
func TestCatalogConcurrentUpdate_NoLostUpdates(t *testing.T) {
	const (
		workersPerStorage = 2
		updatesPerWorker  = 5
		// hold widens the window between an update's read and its commit,
		// so that the workers' updates overlap and conflicts occur.
		hold = time.Millisecond
	)
	ctx := context.Background()
	for _, b := range updateIndexBackends() {
		t.Run(b.name, func(t *testing.T) {
			ck := &conflictCountingKV{KV: b.newKV(t)}
			stA := newStorageOver(t, ck)
			if err := stA.PutEntry(ctx, oldUpdateIndexEntry()); err != nil {
				t.Fatalf("PutEntry() error = %v", err)
			}
			start, err := stA.GetEntry(ctx, updateIndexKey)
			if err != nil {
				t.Fatalf("GetEntry(start) error = %v", err)
			}
			storages := []*kvStorage{stA.(*kvStorage), otherStorageOver(ck)}

			var (
				mu       sync.Mutex
				applied  []string
				exhausts int
				wg       sync.WaitGroup
			)
			release := make(chan struct{})
			for si, st := range storages {
				for w := 0; w < workersPerStorage; w++ {
					wg.Add(1)
					go func(st *kvStorage, worker string) {
						defer wg.Done()
						<-release
						for n := 0; n < updatesPerWorker; n++ {
							tag := worker + "-" + strconv.Itoa(n)
							set := addTag(tag, "1")
							err := st.UpdateEntry(ctx, updateIndexKey, func(e *CatalogEntry) error {
								time.Sleep(hold)
								return set(e)
							})
							mu.Lock()
							switch {
							case err == nil:
								applied = append(applied, tag)
							case IsStorageError(err) && isKVConflict(err):
								exhausts++
							default:
								t.Errorf("UpdateEntry(%s) error = %v, want nil or the conflict error of used-up attempts", tag, err)
							}
							mu.Unlock()
						}
					}(st, "s"+strconv.Itoa(si)+"w"+strconv.Itoa(w))
				}
			}
			close(release)
			wg.Wait()

			got, err := stA.GetEntry(ctx, updateIndexKey)
			if err != nil {
				t.Fatalf("GetEntry() error = %v", err)
			}
			for _, tag := range applied {
				if got.Tags[tag] != "1" {
					t.Errorf("tag %s: UpdateEntry returned nil but the tag is not in the entry: a lost update", tag)
				}
				res, err := stA.Indexes().ListByTag(ctx, tag, "1", nil)
				assertIndexKeys(t, "ListByTag("+tag+")", res, err, updateIndexKey)
			}
			if want := start.Version + uint64(len(applied)); got.Version != want {
				t.Errorf("version = %d, want %d (start %d plus %d applied updates)", got.Version, want, start.Version, len(applied))
			}
			if total := len(storages) * workersPerStorage * updatesPerWorker; len(applied)+exhausts != total {
				t.Errorf("updates accounted = %d, want %d", len(applied)+exhausts, total)
			}
			conflicts := ck.conflicts.Load()
			if conflicts == 0 {
				t.Errorf("no conflict occurred: the updates never overlapped, so the test proved nothing")
			}
			t.Logf("applied %d, attempts used up %d, conflicts %d", len(applied), exhausts, conflicts)
		})
	}
}
