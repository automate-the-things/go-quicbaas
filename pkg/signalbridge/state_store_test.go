// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

package signalbridge

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestFileStateStore_ReopenAndCopyIsolation persists conversation,
// account, and a populated invocation map, reopens on the same path, and
// verifies the returned records are deep copies that cannot corrupt the
// store when mutated by the caller.
func TestFileStateStore_ReopenAndCopyIsolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested")
	store, err := NewFileStateStore(path)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	conv := &ConversationState{
		ConversationID:       "conv-1",
		Kind:                 ConversationDM,
		AttachedSessionID:    "sess-1",
		InvocationTimestamps: map[string]int64{"inv-1": 99},
	}
	if err := store.SaveConversation(conv); err != nil {
		t.Fatalf("save conv: %v", err)
	}
	if err := store.SaveAccount(&SignalAccount{ACI: "aci-1", Password: "pw"}); err != nil {
		t.Fatalf("save account: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := NewFileStateStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, err := reopened.LoadConversation("conv-1")
	if err != nil {
		t.Fatalf("load conv: %v", err)
	}
	if got.AttachedSessionID != "sess-1" || got.InvocationTimestamps["inv-1"] != 99 {
		t.Fatalf("loaded conv wrong: %+v", got)
	}
	got.InvocationTimestamps["inv-1"] = 0
	again, _ := reopened.LoadConversation("conv-1")
	if again.InvocationTimestamps["inv-1"] != 99 {
		t.Fatalf("store record was mutated through returned copy")
	}
	acct, err := reopened.LoadAccount()
	if err != nil || acct.ACI != "aci-1" {
		t.Fatalf("account = %+v err %v", acct, err)
	}
	list, err := reopened.ListConversations()
	if err != nil || len(list) != 1 {
		t.Fatalf("list len = %d err %v", len(list), err)
	}
}

// recordFiles returns the record files under a state path and fails when one,
// or a directory above it, is open to group or others.
func recordFiles(t *testing.T, statePath string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(filepath.Join(statePath, stateDirName), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			t.Errorf("%s has mode %o, want owner only", path, perm)
		}
		if !d.IsDir() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	return files
}

// TestFileStateStore_SaveIsOnDiskBeforeClose: a second opening reads what the
// first saved without a Close, and the files are the owner's only.
func TestFileStateStore_SaveIsOnDiskBeforeClose(t *testing.T) {
	path := t.TempDir()
	store, err := NewFileStateStore(path)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, seq := range []uint64{1, 2} {
		if err := store.SaveConversation(&ConversationState{ConversationID: "c", LastDeliveredSeq: seq}); err != nil {
			t.Fatalf("save: %v", err)
		}
	}
	if err := store.SaveAccount(&SignalAccount{ACI: "aci", Password: "pw"}); err != nil {
		t.Fatalf("save account: %v", err)
	}
	if files := recordFiles(t, path); len(files) != 2 {
		t.Fatalf("record files = %v, want one conversation and one account", files)
	}
	other, err := NewFileStateStore(path)
	if err != nil {
		t.Fatalf("second opening: %v", err)
	}
	t.Cleanup(func() { _ = other.Close() })
	got, err := other.LoadConversation("c")
	if err != nil || got.LastDeliveredSeq != 2 {
		t.Fatalf("conversation = %+v, %v; want the last save", got, err)
	}
	if acct, err := other.LoadAccount(); err != nil || acct.Password != "pw" {
		t.Fatalf("account = %+v, %v; want the saved one", acct, err)
	}
}

// TestFileStateStore_CorruptRecords surfaces storage errors, never "not
// found" or a shorter list.
func TestFileStateStore_CorruptRecords(t *testing.T) {
	path := t.TempDir()
	store, err := NewFileStateStore(path)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.SaveConversation(&ConversationState{ConversationID: "c"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := store.SaveAccount(&SignalAccount{ACI: "aci"}); err != nil {
		t.Fatalf("save account: %v", err)
	}
	for _, file := range recordFiles(t, path) {
		if err := os.WriteFile(file, []byte("{not valid json"), 0o600); err != nil {
			t.Fatalf("damage: %v", err)
		}
	}
	if _, err := store.LoadConversation("c"); !IsKind(err, ErrKindStorage) {
		t.Errorf("LoadConversation = %v, want storage", err)
	}
	if _, err := store.LoadAccount(); !IsKind(err, ErrKindStorage) {
		t.Errorf("LoadAccount = %v, want storage", err)
	}
	if _, err := store.ListConversations(); !IsKind(err, ErrKindStorage) {
		t.Errorf("ListConversations = %v, want storage", err)
	}
}

// TestFileStateStore_UnusableStatePath: a state path that is a file is refused.
func TestFileStateStore_UnusableStatePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := NewFileStateStore(path); !IsKind(err, ErrKindStorage) {
		t.Fatalf("want storage, got %v", err)
	}
}

// TestFileStateStore_SaveConversation_Invalid rejects nil and empty IDs.
func TestFileStateStore_SaveConversation_Invalid(t *testing.T) {
	store, _ := NewFileStateStore(t.TempDir())
	if err := store.SaveConversation(nil); !IsKind(err, ErrKindInvalidInput) {
		t.Fatalf("nil: want invalid_input, got %v", err)
	}
	if err := store.SaveConversation(&ConversationState{}); !IsKind(err, ErrKindInvalidInput) {
		t.Fatalf("empty id: want invalid_input, got %v", err)
	}
}

// TestFileStateStore_SaveAccount_Invalid rejects nil.
func TestFileStateStore_SaveAccount_Invalid(t *testing.T) {
	store, _ := NewFileStateStore(t.TempDir())
	if err := store.SaveAccount(nil); !IsKind(err, ErrKindInvalidInput) {
		t.Fatalf("want invalid_input, got %v", err)
	}
}

// TestFileStateStore_ListConversations enumerates persisted records.
func TestFileStateStore_ListConversations(t *testing.T) {
	store, _ := NewFileStateStore(t.TempDir())
	for _, id := range []string{"a", "b", "c"} {
		if err := store.SaveConversation(&ConversationState{ConversationID: id}); err != nil {
			t.Fatalf("save %s: %v", id, err)
		}
	}
	list, err := store.ListConversations()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("len = %d, want 3", len(list))
	}
}

// TestMemoryStateStore_CopyIsolation ensures returned records are copies.
func TestMemoryStateStore_CopyIsolation(t *testing.T) {
	store := NewMemoryStateStore()
	conv := &ConversationState{ConversationID: "c", InvocationTimestamps: map[string]int64{"i": 1}}
	if err := store.SaveConversation(conv); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := store.LoadConversation("c")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	got.InvocationTimestamps["i"] = 0
	again, _ := store.LoadConversation("c")
	if again.InvocationTimestamps["i"] != 1 {
		t.Fatalf("memory store record mutated through copy")
	}
	list, err := store.ListConversations()
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %d %v", len(list), err)
	}
}
