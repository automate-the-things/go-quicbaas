package fleet

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbstorage "github.com/jeremyhahn/go-qrdb/sdk/go/storage"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

func newSessionStoreRuntime(t *testing.T, workDir string) *Runtime {
	t.Helper()
	rt, err := NewRuntime(RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
		Logger:   &testLogger{t: t},
		WorkDir:  workDir,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	return rt
}

// persistedSessionIDs lists the session IDs the runtime's store holds.
func persistedSessionIDs(t *testing.T, rt *Runtime) map[string]PersistedSession {
	t.Helper()
	loaded, err := rt.LoadPersistedSessions(context.Background())
	if err != nil {
		t.Fatalf("LoadPersistedSessions: %v", err)
	}
	out := make(map[string]PersistedSession, len(loaded))
	for _, p := range loaded {
		out[p.SessionID] = p
	}
	return out
}

func seedPersistedSession(t *testing.T, rt *Runtime, tenantID, sessionID string) {
	t.Helper()
	if err := rt.persistSession(tenantID, "acp", &orchestration.Session{ID: sessionID, WorkDir: "/w/" + sessionID, CreatedAt: time.Now().UnixNano()}); err != nil {
		t.Fatalf("persistSession(%s): %v", sessionID, err)
	}
}

func openTestSessionStore(t *testing.T) (*sessionStore, qrdbstorage.Storage) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "sessions")
	stg, err := qrdbstorage.NewFileStorage(dir)
	if err != nil {
		t.Fatalf("NewFileStorage: %v", err)
	}
	d, err := qrdbsdk.NewDAO(newStorageKVStore(stg), sessionEntityType, func() *sessionRecord { return &sessionRecord{} })
	if err != nil {
		t.Fatalf("NewDAO: %v", err)
	}
	return &sessionStore{dao: d}, stg
}

// TestSessionStore_RecordsSurviveARestart: a record written by one runtime is
// read back, with every field, by a second runtime on the same work directory.
func TestSessionStore_RecordsSurviveARestart(t *testing.T) {
	t.Parallel()
	workDir := t.TempDir()
	first := newSessionStoreRuntime(t, workDir)
	created := time.Unix(0, 1_700_000_000_000_000_000).UTC()
	if err := first.persistSession("tenant-a", "acp", &orchestration.Session{ID: "ses-a", WorkDir: "/w/a", CreatedAt: created.UnixNano()}); err != nil {
		t.Fatalf("persistSession: %v", err)
	}
	seedPersistedSession(t, first, "tenant-b", "ses-b")

	got := persistedSessionIDs(t, newSessionStoreRuntime(t, workDir))
	if len(got) != 2 {
		t.Fatalf("restarted runtime read %d records, want 2: %+v", len(got), got)
	}
	a := got["ses-a"]
	if a.TenantID != "tenant-a" || a.Backend != "acp" || a.WorkspacePath != "/w/a" || !a.CreatedAt.Equal(created) {
		t.Fatalf("record ses-a read back as %+v", a)
	}
	if got["ses-b"].TenantID != "tenant-b" {
		t.Fatalf("record ses-b read back as %+v", got["ses-b"])
	}
}

// TestSessionStore_RemoveTakesOnlyItsOwnRecord: removing one session leaves
// the others, and an ID that names no record (including path-like IDs) is a
// no-op.
func TestSessionStore_RemoveTakesOnlyItsOwnRecord(t *testing.T) {
	t.Parallel()
	rt := newSessionStoreRuntime(t, t.TempDir())
	seedPersistedSession(t, rt, "tenant-a", "keep")
	seedPersistedSession(t, rt, "tenant-a", "drop")

	for _, id := range []string{"../keep", "a/../../keep", "..", "never-existed"} {
		rt.removePersistedSession(id)
	}
	rt.removePersistedSession("drop")

	got := persistedSessionIDs(t, rt)
	if _, ok := got["keep"]; !ok || len(got) != 1 {
		t.Fatalf("after removing drop, store holds %+v, want only keep", got)
	}
}

// TestSessionStore_RepersistReplacesTheSameSession: persisting a session a
// second time replaces its record rather than refusing or duplicating it.
func TestSessionStore_RepersistReplacesTheSameSession(t *testing.T) {
	t.Parallel()
	rt := newSessionStoreRuntime(t, t.TempDir())
	seedPersistedSession(t, rt, "tenant-a", "ses-1")
	if err := rt.persistSession("tenant-a", "acp", &orchestration.Session{ID: "ses-1", WorkDir: "/w/moved", CreatedAt: 1}); err != nil {
		t.Fatalf("second persistSession: %v", err)
	}
	got := persistedSessionIDs(t, rt)
	if len(got) != 1 || got["ses-1"].WorkspacePath != "/w/moved" {
		t.Fatalf("store holds %+v, want one ses-1 at /w/moved", got)
	}
}

// TestSessionStore_PutRefusesASlotHeldByAnotherSession is the guarded write:
// a record whose entity ID another session holds is refused, and the other
// session's record is left as it was.
func TestSessionStore_PutRefusesASlotHeldByAnotherSession(t *testing.T) {
	t.Parallel()
	store, _ := openTestSessionStore(t)
	ctx := context.Background()
	// "holder" occupies the slot "intruder" hashes to.
	holder := &sessionRecord{ID: sessionEntityID("intruder"), SessionID: "holder", TenantID: "tenant-a"}
	if err := store.dao.Save(ctx, holder); err != nil {
		t.Fatalf("seed holder: %v", err)
	}

	err := store.put(ctx, &sessionRecord{SessionID: "intruder", TenantID: "tenant-b"})
	var collision *SessionIDCollisionError
	if !errors.As(err, &collision) || collision.HeldBy != "holder" || collision.SessionID != "intruder" {
		t.Fatalf("put into a held slot = %v, want *SessionIDCollisionError held by holder", err)
	}
	kept, err := store.dao.Get(ctx, sessionEntityID("intruder"))
	if err != nil || kept.SessionID != "holder" || kept.TenantID != "tenant-a" {
		t.Fatalf("held record after refused put = %+v, %v; want holder of tenant-a", kept, err)
	}

	// remove of the intruder must not delete the holder's record either.
	if err := store.remove(ctx, "intruder"); err != nil {
		t.Fatalf("remove intruder: %v", err)
	}
	if _, err := store.dao.Get(ctx, sessionEntityID("intruder")); err != nil {
		t.Fatalf("remove of intruder deleted holder's record: %v", err)
	}
}

// TestSessionStore_ConcurrentCreatesOfOneSlotHaveOneWinner: of many sessions
// racing for one slot, exactly one is stored and every other is refused.
func TestSessionStore_ConcurrentCreatesOfOneSlotHaveOneWinner(t *testing.T) {
	t.Parallel()
	store, _ := openTestSessionStore(t)
	ctx := context.Background()
	const racers = 16
	var wins, refusals atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := &sessionRecord{ID: 42, SessionID: "racer-" + string(rune('a'+i))}
			stored, err := store.dao.SaveIfAbsent(ctx, rec)
			if err != nil {
				t.Errorf("SaveIfAbsent: %v", err)
				return
			}
			if stored {
				wins.Add(1)
			} else {
				refusals.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if wins.Load() != 1 || refusals.Load() != racers-1 {
		t.Fatalf("wins=%d refusals=%d, want 1 and %d", wins.Load(), refusals.Load(), racers-1)
	}
}

// TestSessionStore_AnUnreadableRecordIsReported: a record the DAO cannot
// decode is reported with a typed error beside the readable records, never
// silently dropped.
func TestSessionStore_AnUnreadableRecordIsReported(t *testing.T) {
	t.Parallel()
	store, stg := openTestSessionStore(t)
	ctx := context.Background()
	for _, id := range []string{"ses-1", "ses-2"} {
		if err := store.put(ctx, &sessionRecord{SessionID: id}); err != nil {
			t.Fatalf("put %s: %v", id, err)
		}
	}
	keys, err := stg.List(nil)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var recordKey []byte
	for _, k := range keys {
		if strings.HasSuffix(string(k), fmt.Sprint(sessionEntityID("ses-1"))) {
			recordKey = k
		}
	}
	if recordKey == nil {
		t.Fatalf("no record key under %q in %q", sessionEntityType, keys)
	}
	if err := stg.Set(recordKey, []byte("{not json")); err != nil {
		t.Fatalf("Set: %v", err)
	}

	readable, err := store.list(ctx)
	var decodeErr *PersistSessionDecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("list over an unreadable record = %v, want *PersistSessionDecodeError", err)
	}
	if len(readable) != 1 || readable[0].SessionID != "ses-2" {
		t.Fatalf("list returned %+v alongside the error, want only ses-2", readable)
	}
}

// TestSessionStore_UnopenableStoreIsTyped: a work directory whose sessions
// path is not a directory fails the load with the open step named, and
// Spawn still succeeds (the backend already holds the session).
func TestSessionStore_UnopenableStoreIsTyped(t *testing.T) {
	t.Parallel()
	workDir := t.TempDir()
	stg, err := qrdbstorage.NewFileStorage(workDir)
	if err != nil {
		t.Fatalf("NewFileStorage: %v", err)
	}
	if err := stg.Set([]byte("sessions"), []byte("a file, not a directory")); err != nil {
		t.Fatalf("Set: %v", err)
	}
	rt := newSessionStoreRuntime(t, workDir)

	if _, err := rt.Spawn(context.Background(), "tenant-a", nil, "acp", &orchestration.SpawnRequest{WorkDir: workDir}); err != nil {
		t.Fatalf("Spawn with an unopenable session store: %v", err)
	}
	_, loadErr := rt.LoadPersistedSessions(context.Background())
	var ioErr *PersistSessionIOError
	if !errors.As(loadErr, &ioErr) || ioErr.Op != "open-store" {
		t.Fatalf("LoadPersistedSessions = %v, want *PersistSessionIOError with Op open-store", loadErr)
	}
}

// TestStorageKVStore_GuardedWrites drives each conditional write's refusal.
func TestStorageKVStore_GuardedWrites(t *testing.T) {
	t.Parallel()
	stg, err := qrdbstorage.NewFileStorage(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStorage: %v", err)
	}
	kv := newStorageKVStore(stg)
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

// TestStorageKVStore_RefusesIndexes: the store keeps no indexes, so a
// declaration of one and every index query are refused, never silently empty.
func TestStorageKVStore_RefusesIndexes(t *testing.T) {
	t.Parallel()
	stg, err := qrdbstorage.NewFileStorage(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStorage: %v", err)
	}
	kv := newStorageKVStore(stg)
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
