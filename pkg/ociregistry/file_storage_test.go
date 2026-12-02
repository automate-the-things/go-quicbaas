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

package ociregistry

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestFileStorageClient_PutGetDelete(t *testing.T) {
	c, err := NewFileStorageClient(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStorageClient: %v", err)
	}
	ctx := context.Background()

	if err := c.Put(ctx, "blobs", "abc:def", []byte("hello"), 0); err != nil {
		t.Fatalf("Put: %v", err)
	}
	data, ok, err := c.Get(ctx, "blobs", "abc:def")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !ok || string(data) != "hello" {
		t.Errorf("Get returned (%q, %v)", data, ok)
	}
	if err := c.Delete(ctx, "blobs", "abc:def"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	_, ok, err = c.Get(ctx, "blobs", "abc:def")
	if err != nil {
		t.Errorf("Get after delete: unexpected error %v", err)
	}
	if ok {
		t.Error("Get after delete returned ok=true")
	}
}

func TestFileStorageClient_GetMissing(t *testing.T) {
	c, _ := NewFileStorageClient(t.TempDir())
	_, ok, err := c.Get(context.Background(), "blobs", "nope")
	if err != nil {
		t.Errorf("expected nil error for missing key, got %v", err)
	}
	if ok {
		t.Error("expected ok=false for missing key")
	}
}

func TestFileStorageClient_List(t *testing.T) {
	c, _ := NewFileStorageClient(t.TempDir())
	ctx := context.Background()
	keys := []string{"alpha:1", "alpha:2", "beta:1"}
	for _, k := range keys {
		if err := c.Put(ctx, "m", k, []byte(k), 0); err != nil {
			t.Fatalf("Put %s: %v", k, err)
		}
	}
	got, _, _, err := c.List(ctx, "m", "alpha", 0, "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 2 || got[0] != "alpha:1" || got[1] != "alpha:2" {
		t.Errorf("List = %v, want [alpha:1 alpha:2]", got)
	}
}

func TestFileStorageClient_ListPagination(t *testing.T) {
	c, _ := NewFileStorageClient(t.TempDir())
	ctx := context.Background()
	for _, k := range []string{"a", "b", "c", "d"} {
		_ = c.Put(ctx, "m", k, []byte(k), 0)
	}
	page1, next, more, err := c.List(ctx, "m", "", 2, "")
	if err != nil {
		t.Fatalf("List page1: %v", err)
	}
	if len(page1) != 2 || !more {
		t.Errorf("page1=%v more=%v", page1, more)
	}
	page2, _, _, _ := c.List(ctx, "m", "", 2, next)
	if len(page2) != 2 {
		t.Errorf("page2=%v", page2)
	}
}

func TestFileStorageClient_RoundTripsExoticKeys(t *testing.T) {
	c, _ := NewFileStorageClient(t.TempDir())
	ctx := context.Background()
	for _, k := range []string{"repo/x:tag", "sha256:" + repeat64("a"), "with space"} {
		if err := c.Put(ctx, "m", k, []byte(k), 0); err != nil {
			t.Fatalf("Put %s: %v", k, err)
		}
		got, ok, err := c.Get(ctx, "m", k)
		if err != nil || !ok || string(got) != k {
			t.Errorf("RoundTrip %s failed: ok=%v err=%v got=%q", k, ok, err, got)
		}
	}
	keys, _, _, err := c.List(ctx, "m", "", 0, "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(keys) != 3 {
		t.Errorf("expected 3 keys after roundtrip, got %v", keys)
	}
}

// newContainedFileStorage returns a client rooted at <parent>/root, so a
// test can check that nothing appears beside the root.
func newContainedFileStorage(t *testing.T) (c *FileStorageClient, parent, root string) {
	t.Helper()
	parent = t.TempDir()
	root = filepath.Join(parent, "root")
	c, err := NewFileStorageClient(root)
	if err != nil {
		t.Fatalf("NewFileStorageClient: %v", err)
	}
	return c, parent, root
}

// requireDirNames fails unless dir holds exactly the given names.
func requireDirNames(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir %s: %v", dir, err)
	}
	got := make([]string, 0, len(entries))
	for _, e := range entries {
		got = append(got, e.Name())
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("%s holds %q, want %q", dir, got, want)
	}
}

func TestFileStorage_TmpSuffixKeysDoNotCollide(t *testing.T) {
	c, _ := NewFileStorageClient(t.TempDir())
	ctx := context.Background()
	if err := c.Put(ctx, "m", "app:v1.tmp", []byte("A"), 0); err != nil {
		t.Fatalf("Put app:v1.tmp: %v", err)
	}
	if err := c.Put(ctx, "m", "app:v1", []byte("B"), 0); err != nil {
		t.Fatalf("Put app:v1: %v", err)
	}
	for k, want := range map[string]string{"app:v1.tmp": "A", "app:v1": "B"} {
		got, ok, err := c.Get(ctx, "m", k)
		if err != nil || !ok || string(got) != want {
			t.Errorf("Get %s = %q ok=%v err=%v, want %q", k, got, ok, err, want)
		}
	}
	keys, _, _, err := c.List(ctx, "m", "", 0, "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if strings.Join(keys, ",") != "app:v1,app:v1.tmp" {
		t.Errorf("List = %q, want [app:v1 app:v1.tmp]", keys)
	}
}

func TestFileStorage_RejectsBadEntityType(t *testing.T) {
	c, parent, root := newContainedFileStorage(t)
	ctx := context.Background()
	for _, et := range []string{"../x", "a/b", "A", ""} {
		if err := c.Put(ctx, et, "k", []byte("v"), 0); err == nil {
			t.Errorf("Put with entity type %q succeeded", et)
		}
		if _, _, err := c.Get(ctx, et, "k"); err == nil {
			t.Errorf("Get with entity type %q succeeded", et)
		}
		if err := c.Delete(ctx, et, "k"); err == nil {
			t.Errorf("Delete with entity type %q succeeded", et)
		}
		if _, _, _, err := c.List(ctx, et, "", 0, ""); err == nil {
			t.Errorf("List with entity type %q succeeded", et)
		}
	}
	requireDirNames(t, parent, "root")
	requireDirNames(t, root)
}

func TestFileStorage_DotKeysStayInside(t *testing.T) {
	c, parent, root := newContainedFileStorage(t)
	ctx := context.Background()
	keys := []string{"..", "../escape", ".hidden"}
	for _, k := range keys {
		if err := c.Put(ctx, "m", k, []byte(k), 0); err != nil {
			t.Fatalf("Put %q: %v", k, err)
		}
		got, ok, err := c.Get(ctx, "m", k)
		if err != nil || !ok || string(got) != k {
			t.Errorf("Get %q = %q ok=%v err=%v", k, got, ok, err)
		}
	}
	listed, _, _, err := c.List(ctx, "m", "", 0, "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	sort.Strings(keys)
	if strings.Join(listed, "\n") != strings.Join(keys, "\n") {
		t.Errorf("List = %q, want %q", listed, keys)
	}
	requireDirNames(t, parent, "root")
	requireDirNames(t, root, "m")
	dir := filepath.Join(root, "m")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != len(keys) {
		t.Fatalf("%s holds %d entries, want %d", dir, len(entries), len(keys))
	}
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			t.Errorf("unexpected entry %q in %s", e.Name(), dir)
		}
	}
}
