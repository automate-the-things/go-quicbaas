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

package kvstore_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbstorage "github.com/jeremyhahn/go-qrdb/sdk/go/storage"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
)

// note is the entity the FileDAO tests store.
type note struct {
	ID   uint64 `json:"id"`
	Text string `json:"text"`
}

func (n *note) EntityID() uint64      { return n.ID }
func (n *note) SetEntityID(id uint64) { n.ID = id }

func openNotes(t *testing.T, dir string) *kvstore.FileDAO[*note] {
	t.Helper()
	d, err := kvstore.OpenFileDAO(dir, "notes", func() *note { return &note{} })
	if err != nil {
		t.Fatalf("OpenFileDAO: %v", err)
	}
	return d
}

// TestOpenFileDAO_RecordsSurviveReopenAndArePrivate: a record saved through
// one opening is read by the next, and only the owner can read its file.
func TestOpenFileDAO_RecordsSurviveReopenAndArePrivate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "store")
	first := openNotes(t, dir)
	if err := first.Save(ctx, &note{ID: 1, Text: "kept"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	second := openNotes(t, dir)
	t.Cleanup(func() { _ = second.Close() })
	got, err := second.Get(ctx, 1)
	if err != nil || got.Text != "kept" {
		t.Fatalf("Get after reopen = %+v, %v; want the saved record", got, err)
	}
	if _, err := second.Get(ctx, 2); !qrdbsdk.IsDAONotFound(err) {
		t.Fatalf("Get of an absent record = %v, want not found", err)
	}

	files := 0
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			t.Errorf("%s has mode %o, want no group or other access", path, perm)
		}
		if !d.IsDir() {
			files++
		}
		return nil
	}); err != nil {
		t.Fatalf("WalkDir: %v", err)
	}
	if files == 0 {
		t.Fatal("no record file found")
	}
}

// TestOpenFileDAO_PathIsAFile: a path that cannot be a directory is a typed
// open error.
func TestOpenFileDAO_PathIsAFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	_, err := kvstore.OpenFileDAO(path, "notes", func() *note { return &note{} })
	var opErr *kvstore.OpError
	if !errors.As(err, &opErr) || opErr.Op != "open" {
		t.Fatalf("OpenFileDAO on a file = %v, want *OpError with Op open", err)
	}
}

// TestEntityStore_GuardedWrites drives each conditional write's refusal.
func TestEntityStore_GuardedWrites(t *testing.T) {
	t.Parallel()
	stg, err := qrdbstorage.NewFileStorage(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStorage: %v", err)
	}
	kv := kvstore.NewEntityStore(stg)
	ctx := context.Background()

	if ok, err := kv.PutIfAbsent(ctx, "t/k", []byte("v1")); err != nil || !ok {
		t.Fatalf("first PutIfAbsent = %v, %v; want stored", ok, err)
	}
	if ok, err := kv.PutIfAbsent(ctx, "t/k", []byte("v2")); err != nil || ok {
		t.Fatalf("second PutIfAbsent = %v, %v; want refused", ok, err)
	}
	if ok, err := kv.CompareAndSwap(ctx, "t/k", []byte("stale"), []byte("v3")); err != nil || ok {
		t.Fatalf("CompareAndSwap on a stale value = %v, %v; want refused", ok, err)
	}
	if ok, err := kv.CompareAndSwap(ctx, "t/absent", nil, []byte("v")); err != nil || ok {
		t.Fatalf("CompareAndSwap on an absent key = %v, %v; want refused", ok, err)
	}
	if ok, err := kv.CompareAndDelete(ctx, "t/k", []byte("stale")); err != nil || ok {
		t.Fatalf("CompareAndDelete on a stale value = %v, %v; want refused", ok, err)
	}
	if v, _ := kv.Get(ctx, "t/k"); string(v) != "v1" {
		t.Fatalf("value after refused writes = %q, want v1", v)
	}
	if ok, err := kv.CompareAndSwap(ctx, "t/k", []byte("v1"), []byte("v3")); err != nil || !ok {
		t.Fatalf("CompareAndSwap on the current value = %v, %v; want swapped", ok, err)
	}
	if ok, err := kv.CompareAndDelete(ctx, "t/k", []byte("v3")); err != nil || !ok {
		t.Fatalf("CompareAndDelete on the current value = %v, %v; want deleted", ok, err)
	}
	if exists, err := kv.Exists(ctx, "t/k"); err != nil || exists {
		t.Fatalf("Exists after delete = %v, %v; want absent", exists, err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if ok, err := kv.PutIfAbsent(cancelled, "t/c", []byte("v")); err == nil || ok {
		t.Fatalf("PutIfAbsent on a cancelled context = %v, %v; want refused with an error", ok, err)
	}
	if err := kv.Put(cancelled, "t/c", []byte("v")); err == nil {
		t.Fatal("Put on a cancelled context succeeded")
	}
}

// TestEntityStore_RefusesIndexes: the store keeps no indexes, so a
// declaration of one and every index query are refused, never silently empty.
func TestEntityStore_RefusesIndexes(t *testing.T) {
	t.Parallel()
	stg, err := qrdbstorage.NewFileStorage(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStorage: %v", err)
	}
	kv := kvstore.NewEntityStore(stg)
	ctx := context.Background()
	if err := kv.RegisterEntityIndexes("t", nil); err != nil {
		t.Fatalf("RegisterEntityIndexes with none: %v", err)
	}
	if err := kv.RegisterEntityIndexes("t", []qrdbsdk.EntityIndex{{}}); !errors.Is(err, qrdbsdk.ErrKVIndexUnsupported) {
		t.Fatalf("RegisterEntityIndexes with one = %v, want ErrKVIndexUnsupported", err)
	}
	if _, err := kv.QueryIndex(ctx, "t.F", nil); !errors.Is(err, qrdbsdk.ErrKVIndexUnsupported) {
		t.Fatalf("QueryIndex = %v", err)
	}
	if _, err := kv.ScanIndex(ctx, "t.F", nil, nil); !errors.Is(err, qrdbsdk.ErrKVIndexUnsupported) {
		t.Fatalf("ScanIndex = %v", err)
	}
	if _, err := kv.QueryCompoundIndex(ctx, "t.F", nil); !errors.Is(err, qrdbsdk.ErrKVIndexUnsupported) {
		t.Fatalf("QueryCompoundIndex = %v", err)
	}
	if _, err := kv.ScanCompoundIndex(ctx, "t.F", nil, nil, nil); !errors.Is(err, qrdbsdk.ErrKVIndexUnsupported) {
		t.Fatalf("ScanCompoundIndex = %v", err)
	}
}
