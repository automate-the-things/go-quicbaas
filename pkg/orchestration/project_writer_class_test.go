// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package orchestration

import (
	"context"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// projectWriters is every writer record a project can be held by: the four
// classes, controller with its owner.
var projectWriters = []writerclass.Record{
	{Class: writerclass.ClassSeed},
	{Class: writerclass.ClassAPI},
	{Class: writerclass.ClassDescriptor},
	{Class: writerclass.ClassController, Owner: writerclass.OwnerReference{Kind: "service", Name: "web"}},
}

func writerCtx(w writerclass.Record) context.Context {
	return writerclass.WithWriter(context.Background(), w)
}

// heldProject stores project p1 of tenant-1 as writer held and returns the
// store.
func heldProject(t *testing.T, held writerclass.Record) ProjectStore {
	t.Helper()
	store := NewProjectStore(newFakeTransactionKV())
	p := newTestProject("p1", "tenant-1", "alpha")
	p.Description = "as created"
	if err := store.Create(writerCtx(held), p); err != nil {
		t.Fatalf("Create as %v: %v", held, err)
	}
	return store
}

// assertRefused checks err is the typed refusal of op on project alpha,
// held by held, from writer.
func assertRefused(t *testing.T, err error, op writerclass.Op, held, writer writerclass.Record) {
	t.Helper()
	var refused *writerclass.RefusedError
	if !errors.As(err, &refused) || !errors.Is(err, writerclass.ErrRefused) {
		t.Fatalf("err = %v, want a *writerclass.RefusedError", err)
	}
	want := writerclass.RefusedError{Op: op, Kind: ProjectWriterKind, Name: "alpha", Held: held, Writer: writer}
	if *refused != want {
		t.Fatalf("refusal = %+v, want %+v", *refused, want)
	}
}

// assertUnchanged checks the stored project is still the one heldProject
// wrote, under its writer.
func assertUnchanged(t *testing.T, store ProjectStore, held writerclass.Record) {
	t.Helper()
	got, err := store.Get(context.Background(), "tenant-1", "p1")
	if err != nil {
		t.Fatalf("Get after a refused write: %v", err)
	}
	if got.Description != "as created" || got.Name != "alpha" || got.Writer != held ||
		got.Provisioning.State == ProvisioningStateDeleting {
		t.Fatalf("refused write changed the project: %+v", got)
	}
}

// TestProjectStore_RecordsWriterClass: a create stores the writer of the
// code path, controller's owner included, and a read gives it back; a
// record the caller put on the project is never stored.
func TestProjectStore_RecordsWriterClass(t *testing.T) {
	for _, w := range projectWriters {
		t.Run(string(w.Class), func(t *testing.T) {
			store := NewInMemoryProjectStore()
			p := newTestProject("p1", "tenant-1", "alpha")
			p.Writer = writerclass.Record{Class: writerclass.ClassController, Owner: writerclass.OwnerReference{Kind: "forged", Name: "x"}}
			if err := store.Create(writerCtx(w), p); err != nil {
				t.Fatalf("Create: %v", err)
			}
			got, err := store.Get(context.Background(), "tenant-1", "p1")
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if got.Writer != w {
				t.Fatalf("stored writer = %+v, want %+v", got.Writer, w)
			}
			byName, err := store.GetByName(context.Background(), "tenant-1", "alpha")
			if err != nil || byName.Writer != w {
				t.Fatalf("GetByName writer = %+v (%v), want %+v", byName, err, w)
			}
		})
	}
}

// TestProjectStore_RefusesOtherClass: an update, a delete or the start of a
// delete from any writer but the project's manager is refused with the
// typed error and leaves the project as it was; its manager's write lands.
func TestProjectStore_RefusesOtherClass(t *testing.T) {
	otherOwner := writerclass.Record{Class: writerclass.ClassController, Owner: writerclass.OwnerReference{Kind: "service", Name: "other"}}
	for _, held := range projectWriters {
		writers := append([]writerclass.Record{otherOwner}, projectWriters...)
		for _, writer := range writers {
			if writer == held {
				continue
			}
			t.Run(string(held.Class)+"/by-"+string(writer.Class)+"-"+writer.Owner.Name, func(t *testing.T) {
				store := heldProject(t, held)
				changed := newTestProject("p1", "tenant-1", "alpha")
				changed.Description = "changed by another class"
				assertRefused(t, store.Update(writerCtx(writer), changed), writerclass.OpUpdate, held, writer)
				assertUnchanged(t, store, held)

				renamed := newTestProject("p1", "tenant-1", "beta")
				assertRefused(t, store.Update(writerCtx(writer), renamed), writerclass.OpUpdate, held, writer)
				assertUnchanged(t, store, held)
				if _, err := store.GetByName(context.Background(), "tenant-1", "beta"); !errors.Is(err, ErrProjectNotFound) {
					t.Fatalf("a refused rename reserved the new name: %v", err)
				}

				assertRefused(t, store.Delete(writerCtx(writer), "tenant-1", "p1"), writerclass.OpDelete, held, writer)
				assertUnchanged(t, store, held)

				cur, err := store.Get(context.Background(), "tenant-1", "p1")
				if err != nil {
					t.Fatalf("Get: %v", err)
				}
				versioned := store.(ProjectVersionedDeleter)
				assertRefused(t, versioned.DeleteIfUnchanged(writerCtx(writer), "tenant-1", "p1", cur.UpdatedAt), writerclass.OpDelete, held, writer)
				assertUnchanged(t, store, held)

				marker := store.(ProjectDeletingMarker)
				_, err = marker.MarkDeleting(writerCtx(writer), "tenant-1", "p1", cur.UpdatedAt)
				assertRefused(t, err, writerclass.OpDelete, held, writer)
				assertUnchanged(t, store, held)
			})
		}

		t.Run(string(held.Class)+"/by-its-manager", func(t *testing.T) {
			store := heldProject(t, held)
			changed := newTestProject("p1", "tenant-1", "beta")
			changed.Description = "changed by its manager"
			if err := store.Update(writerCtx(held), changed); err != nil {
				t.Fatalf("manager Update: %v", err)
			}
			got, err := store.Get(context.Background(), "tenant-1", "p1")
			if err != nil || got.Description != "changed by its manager" || got.Writer != held {
				t.Fatalf("after manager Update: %+v (%v)", got, err)
			}
			if err := store.Delete(writerCtx(held), "tenant-1", "p1"); err != nil {
				t.Fatalf("manager Delete: %v", err)
			}
			if _, err := store.Get(context.Background(), "tenant-1", "p1"); !errors.Is(err, ErrProjectNotFound) {
				t.Fatalf("project survived its manager's delete: %v", err)
			}
		})
	}
}

// TestProjectStore_RefusesNoClass: a write whose code path set no writer,
// or an invalid one, is refused and stores nothing.
func TestProjectStore_RefusesNoClass(t *testing.T) {
	invalid := []writerclass.Record{
		{},
		{Class: "operator"},
		{Class: writerclass.ClassController},
		{Class: writerclass.ClassAPI, Owner: writerclass.OwnerReference{Kind: "service", Name: "web"}},
	}
	api := writerclass.Record{Class: writerclass.ClassAPI}
	for _, w := range invalid {
		t.Run("create/"+string(w.Class), func(t *testing.T) {
			store := NewInMemoryProjectStore()
			ctx := writerCtx(w)
			if w == (writerclass.Record{}) {
				ctx = context.Background()
			}
			err := store.Create(ctx, newTestProject("p1", "tenant-1", "alpha"))
			if !errors.Is(err, writerclass.ErrRefused) {
				t.Fatalf("Create = %v, want a refusal", err)
			}
			if _, err := store.Get(context.Background(), "tenant-1", "p1"); !errors.Is(err, ErrProjectNotFound) {
				t.Fatalf("a refused create stored the project: %v", err)
			}
		})
	}
	t.Run("update-and-delete", func(t *testing.T) {
		store := heldProject(t, api)
		changed := newTestProject("p1", "tenant-1", "alpha")
		changed.Description = "no class"
		assertRefused(t, store.Update(context.Background(), changed), writerclass.OpUpdate, api, writerclass.Record{})
		assertRefused(t, store.Delete(context.Background(), "tenant-1", "p1"), writerclass.OpDelete, api, writerclass.Record{})
		assertUnchanged(t, store, api)
	})
	t.Run("a stored project with no record", func(t *testing.T) {
		kv := newFakeTransactionKV()
		legacy := newTestProject("p1", "tenant-1", "alpha")
		data, perr := marshalProject(legacy)
		if perr != nil {
			t.Fatalf("marshal: %v", perr)
		}
		key, err := projectRecordKey("tenant-1", "p1")
		if err != nil {
			t.Fatalf("projectRecordKey: %v", err)
		}
		if err := kv.Put(context.Background(), key, data); err != nil {
			t.Fatalf("seed: %v", err)
		}
		store := NewProjectStore(kv)
		assertRefused(t, store.Update(writerCtx(api), newTestProject("p1", "tenant-1", "alpha")), writerclass.OpUpdate, writerclass.Record{}, api)
		assertRefused(t, store.Delete(writerCtx(api), "tenant-1", "p1"), writerclass.OpDelete, writerclass.Record{}, api)
	})
}

// TestProjectStore_PlatformStatusWriteKeepsClass: a status write the
// platform marks runs no class check, and neither it nor a manager's write
// changes the recorded class, whatever record the caller put on the project.
func TestProjectStore_PlatformStatusWriteKeepsClass(t *testing.T) {
	descriptor := writerclass.Record{Class: writerclass.ClassDescriptor}
	store := heldProject(t, descriptor)

	status, err := store.Get(context.Background(), "tenant-1", "p1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	status.Provisioning.State = ProvisioningStateReady
	status.Writer = writerclass.Record{Class: writerclass.ClassAPI}
	if err := store.Update(ProjectPlatformWrite(context.Background()), status); err != nil {
		t.Fatalf("platform status Update: %v", err)
	}
	got, err := store.Get(context.Background(), "tenant-1", "p1")
	if err != nil || got.Provisioning.State != ProvisioningStateReady || got.Writer != descriptor {
		t.Fatalf("after the status write: %+v (%v), want state ready held by descriptor", got, err)
	}

	got.Description = "changed by its manager"
	got.Writer = writerclass.Record{Class: writerclass.ClassAPI}
	if err := store.Update(writerCtx(descriptor), got); err != nil {
		t.Fatalf("manager Update: %v", err)
	}
	after, err := store.Get(context.Background(), "tenant-1", "p1")
	if err != nil || after.Writer != descriptor {
		t.Fatalf("a manager write changed the class: %+v (%v)", after, err)
	}

	// A platform mark makes no delete a status write.
	platformAPI := ProjectPlatformWrite(writerCtx(writerclass.Record{Class: writerclass.ClassAPI}))
	if err := store.Delete(platformAPI, "tenant-1", "p1"); !errors.Is(err, writerclass.ErrRefused) {
		t.Fatalf("platform-marked Delete by api = %v, want a refusal", err)
	}
}
