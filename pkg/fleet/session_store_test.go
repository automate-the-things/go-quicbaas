package fleet

import (
	"context"
	"errors"
	"fmt"
	"os"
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
		Logger:   newTestLogger(t),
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
	kv := newStorageKVStore(stg)
	d, err := qrdbsdk.NewDAO(kv, sessionEntityType, func() *sessionRecord { return &sessionRecord{} })
	if err != nil {
		t.Fatalf("NewDAO: %v", err)
	}
	return &sessionStore{dao: d, kv: kv}, stg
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
	// A regular file where the store's directory belongs: no user, root
	// included, can create or open a directory there.
	if err := os.WriteFile(filepath.Join(workDir, "sessions"), []byte("a file, not a directory"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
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

// slotTwinA and slotTwinB are two session IDs with the same FNV-1a 64 hash
// (5668919866452109284), so both map to one record slot through put and
// remove themselves.
const (
	slotTwinA = "8yn0iYCKYHlIj4-BwPqk"
	slotTwinB = "GReLUrM4wMqfg9yzV3KQ"
)

func requireSlotTwins(t *testing.T) {
	t.Helper()
	if sessionEntityID(slotTwinA) != sessionEntityID(slotTwinB) {
		t.Fatalf("slot twins map to %d and %d, want one slot", sessionEntityID(slotTwinA), sessionEntityID(slotTwinB))
	}
}

// hookArm is one armed hook: on the n-th call of op, run runs once.
type hookArm struct {
	op    string
	n     int32
	run   func() error
	calls atomic.Int32
}

// hookedKVStore is the session store's key-value store with a hook that
// runs one function after the n-th call of one operation. The calls are
// counted, not guarded by sync.Once: the function starts store calls that
// pass through the same hook.
type hookedKVStore struct {
	*storageKVStore
	armed atomic.Pointer[hookArm]
}

// arm makes run start after the n-th call of op ("Get", "PutIfAbsent" or
// "Scan") from now on. It is called after seeding and before the operation
// under test.
func (h *hookedKVStore) arm(op string, n int32, run func() error) {
	h.armed.Store(&hookArm{op: op, n: n, run: run})
}

func (h *hookedKVStore) fire(op string) error {
	a := h.armed.Load()
	if a == nil || a.op != op || a.calls.Add(1) != a.n {
		return nil
	}
	return a.run()
}

func (h *hookedKVStore) Get(ctx context.Context, key string) ([]byte, error) {
	v, err := h.storageKVStore.Get(ctx, key)
	_ = h.fire("Get")
	return v, err
}

func (h *hookedKVStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	ok, err := h.storageKVStore.PutIfAbsent(ctx, key, value)
	_ = h.fire("PutIfAbsent")
	return ok, err
}

func (h *hookedKVStore) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	err := h.storageKVStore.Scan(ctx, prefix, fn)
	if hookErr := h.fire("Scan"); hookErr != nil && err == nil {
		err = hookErr
	}
	return err
}

// openHookedSessionStore opens a sessionStore over a hookedKVStore on a file
// storage engine in a temporary directory. wrap, when not nil, wraps that
// storage engine before the store is built on it.
func openHookedSessionStore(t *testing.T, wrap func(qrdbstorage.Storage) qrdbstorage.Storage) (*sessionStore, *hookedKVStore, qrdbstorage.Storage) {
	t.Helper()
	stg, err := qrdbstorage.NewFileStorage(t.TempDir())
	if err != nil {
		t.Fatalf("NewFileStorage: %v", err)
	}
	var used qrdbstorage.Storage = stg
	if wrap != nil {
		used = wrap(stg)
	}
	kv := newStorageKVStore(used)
	hooked := &hookedKVStore{storageKVStore: kv}
	d, err := qrdbsdk.NewDAO(hooked, sessionEntityType, func() *sessionRecord { return &sessionRecord{} })
	if err != nil {
		t.Fatalf("NewDAO: %v", err)
	}
	return &sessionStore{dao: d, kv: kv}, hooked, stg
}

// interference is an operation that runs beside the one under test.
type interference struct {
	op      func() error
	started atomic.Bool
	done    chan struct{}
	err     error
}

func newInterference(op func() error) *interference {
	return &interference{op: op, done: make(chan struct{})}
}

// run starts the operation in a goroutine and returns when it has finished
// or after 250 ms, whichever is first. A correct store holds the operation
// on its lock, so the wait runs out; a store without the lock lets it
// finish inside the window. A slow machine can only hide the fault (the
// operation is still running when the window ends), never fail a correct
// store.
func (i *interference) run() error {
	i.started.Store(true)
	go func() {
		defer close(i.done)
		i.err = i.op()
	}()
	select {
	case <-i.done:
	case <-time.After(250 * time.Millisecond):
	}
	return nil
}

// wait waits for the operation to end and returns its error.
func (i *interference) wait(t *testing.T) error {
	t.Helper()
	if !i.started.Load() {
		t.Fatal("the armed hook never ran the interfering operation")
	}
	<-i.done
	return i.err
}

// listIDs lists the store and checks that no session is returned twice.
func listIDs(t *testing.T, store *sessionStore) ([]string, error) {
	t.Helper()
	got, err := store.list(context.Background())
	ids := make([]string, 0, len(got))
	seen := make(map[string]bool, len(got))
	for _, p := range got {
		if seen[p.SessionID] {
			t.Fatalf("list returned session %q twice", p.SessionID)
		}
		seen[p.SessionID] = true
		ids = append(ids, p.SessionID)
	}
	return ids, err
}

// TestSessionStore_RemoveKeepsAReplacementStoredDuringIt: a record stored
// in the slot while a remove of its earlier holder runs is not deleted by
// that remove.
func TestSessionStore_RemoveKeepsAReplacementStoredDuringIt(t *testing.T) {
	t.Parallel()
	requireSlotTwins(t)
	store, hooked, _ := openHookedSessionStore(t, nil)
	ctx := context.Background()
	if err := store.put(ctx, &sessionRecord{SessionID: slotTwinA}); err != nil {
		t.Fatalf("put %s: %v", slotTwinA, err)
	}
	other := newInterference(func() error {
		if err := store.remove(ctx, slotTwinA); err != nil {
			return err
		}
		return store.put(ctx, &sessionRecord{SessionID: slotTwinB})
	})
	hooked.arm("Get", 1, other.run)

	removeErr := store.remove(ctx, slotTwinA)
	otherErr := other.wait(t)
	if removeErr != nil || otherErr != nil {
		t.Fatalf("remove = %v, interfering remove and put = %v; want both nil", removeErr, otherErr)
	}
	ids, err := listIDs(t, store)
	if err != nil || len(ids) != 1 || ids[0] != slotTwinB {
		t.Fatalf("list = %v, %v; want only %s", ids, err, slotTwinB)
	}
}

// TestSessionStore_PutKeepsAReplacementStoredDuringIt: a record stored in
// the slot while a put of its earlier holder runs is not overwritten by that
// put.
func TestSessionStore_PutKeepsAReplacementStoredDuringIt(t *testing.T) {
	t.Parallel()
	requireSlotTwins(t)
	store, hooked, _ := openHookedSessionStore(t, nil)
	ctx := context.Background()
	if err := store.put(ctx, &sessionRecord{SessionID: slotTwinA}); err != nil {
		t.Fatalf("put %s: %v", slotTwinA, err)
	}
	other := newInterference(func() error {
		if err := store.remove(ctx, slotTwinA); err != nil {
			return err
		}
		return store.put(ctx, &sessionRecord{SessionID: slotTwinB})
	})
	hooked.arm("Get", 1, other.run)

	putErr := store.put(ctx, &sessionRecord{SessionID: slotTwinA, WorkspacePath: "/w/2"})
	otherErr := other.wait(t)
	if putErr != nil || otherErr != nil {
		t.Fatalf("put = %v, interfering remove and put = %v; want both nil", putErr, otherErr)
	}
	ids, err := listIDs(t, store)
	if err != nil || len(ids) != 1 || ids[0] != slotTwinB {
		t.Fatalf("list = %v, %v; want only %s", ids, err, slotTwinB)
	}
}

// TestSessionStore_PutDuringARemoveOfTheSameSession: a put that meets a
// remove of the same session succeeds, and the remove runs after it.
func TestSessionStore_PutDuringARemoveOfTheSameSession(t *testing.T) {
	t.Parallel()
	store, hooked, _ := openHookedSessionStore(t, nil)
	ctx := context.Background()
	if err := store.put(ctx, &sessionRecord{SessionID: "ses-1"}); err != nil {
		t.Fatalf("put ses-1: %v", err)
	}
	other := newInterference(func() error { return store.remove(ctx, "ses-1") })
	hooked.arm("PutIfAbsent", 1, other.run)

	putErr := store.put(ctx, &sessionRecord{SessionID: "ses-1"})
	otherErr := other.wait(t)
	if putErr != nil || otherErr != nil {
		t.Fatalf("put = %v, interfering remove = %v; want both nil", putErr, otherErr)
	}
	ids, err := listIDs(t, store)
	if err != nil || len(ids) != 0 {
		t.Fatalf("list = %v, %v; want empty", ids, err)
	}
}

// firstSessionByEntityID returns the session whose decimal entity ID sorts
// first as a string, the one whose record key sorts first.
func firstSessionByEntityID(ids []string) string {
	first := ids[0]
	for _, id := range ids[1:] {
		if fmt.Sprint(sessionEntityID(id)) < fmt.Sprint(sessionEntityID(first)) {
			first = id
		}
	}
	return first
}

func putSessions(t *testing.T, store *sessionStore, n int) []string {
	t.Helper()
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("ses-%d", i)
		if err := store.put(context.Background(), &sessionRecord{SessionID: id}); err != nil {
			t.Fatalf("put %s: %v", id, err)
		}
		ids = append(ids, id)
	}
	return ids
}

// TestSessionStore_ListIsNotShiftedByARemove: a remove while list reads its
// pages does not shift the pages, so no readable record is left out.
func TestSessionStore_ListIsNotShiftedByARemove(t *testing.T) {
	t.Parallel()
	store, hooked, _ := openHookedSessionStore(t, nil)
	ctx := context.Background()
	ids := putSessions(t, store, sessionLoadPageSize+1)
	first := firstSessionByEntityID(ids)
	other := newInterference(func() error { return store.remove(ctx, first) })
	// Page 1 makes two scans: the count and the page.
	hooked.arm("Scan", 2, other.run)

	got, err := listIDs(t, store)
	if otherErr := other.wait(t); otherErr != nil {
		t.Fatalf("interfering remove: %v", otherErr)
	}
	if err != nil || len(got) != sessionLoadPageSize+1 {
		t.Fatalf("list = %d sessions, %v; want %d and nil", len(got), err, sessionLoadPageSize+1)
	}
}

// TestSessionStore_ListKeepsThePagesReadBeforeAFailure: a page that fails
// after earlier pages were read returns those pages with the typed error.
func TestSessionStore_ListKeepsThePagesReadBeforeAFailure(t *testing.T) {
	t.Parallel()
	store, hooked, _ := openHookedSessionStore(t, nil)
	putSessions(t, store, sessionLoadPageSize+1)
	sentinel := errors.New("page 2 cannot be read")
	// Page 1 makes two scans; the third is the count of page 2.
	hooked.arm("Scan", 3, func() error { return sentinel })

	got, err := listIDs(t, store)
	var decodeErr *PersistSessionDecodeError
	if !errors.As(err, &decodeErr) || !errors.Is(err, sentinel) {
		t.Fatalf("list over a failed page = %v, want *PersistSessionDecodeError wrapping the page's error", err)
	}
	if len(got) != sessionLoadPageSize {
		t.Fatalf("list returned %d sessions alongside the error, want the %d of page 1", len(got), sessionLoadPageSize)
	}
}

// failingGetStorage is a storage engine whose Get fails for one key.
type failingGetStorage struct {
	qrdbstorage.Storage
	failKey atomic.Pointer[string]
	err     error
}

func (f *failingGetStorage) Get(key []byte) ([]byte, error) {
	if k := f.failKey.Load(); k != nil && *k == string(key) {
		return nil, f.err
	}
	return f.Storage.Get(key)
}

// recordKey finds the storage key of sessionID's record.
func recordKey(t *testing.T, stg qrdbstorage.Storage, sessionID string) []byte {
	t.Helper()
	keys, err := stg.List(nil)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, k := range keys {
		if strings.HasSuffix(string(k), fmt.Sprint(sessionEntityID(sessionID))) {
			return k
		}
	}
	t.Fatalf("no record key of %s in %q", sessionID, keys)
	return nil
}

// TestSessionStore_ListKeepsTheRecordsBesideAnUnreadableFile: one record
// file that cannot be read leaves the others readable, and the error names
// the read's cause.
func TestSessionStore_ListKeepsTheRecordsBesideAnUnreadableFile(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("record file cannot be read")
	failing := &failingGetStorage{err: sentinel}
	store, _, stg := openHookedSessionStore(t, func(inner qrdbstorage.Storage) qrdbstorage.Storage {
		failing.Storage = inner
		return failing
	})
	putSessions(t, store, 3)
	key := string(recordKey(t, stg, "ses-1"))
	failing.failKey.Store(&key)

	got, err := listIDs(t, store)
	var decodeErr *PersistSessionDecodeError
	if !errors.As(err, &decodeErr) || !errors.Is(err, sentinel) {
		t.Fatalf("list over an unreadable file = %v, want *PersistSessionDecodeError wrapping the read's error", err)
	}
	if len(got) != 2 {
		t.Fatalf("list returned %v alongside the error, want ses-0 and ses-2", got)
	}
	for _, id := range got {
		if id == "ses-1" {
			t.Fatalf("list returned the unreadable ses-1: %v", got)
		}
	}
}

// TestSessionStore_AnUnreadableRecordIsReportedAcrossPages: a record that
// cannot be decoded is reported when the records span more than one page,
// and no record is returned twice.
func TestSessionStore_AnUnreadableRecordIsReportedAcrossPages(t *testing.T) {
	t.Parallel()
	store, stg := openTestSessionStore(t)
	ids := putSessions(t, store, sessionLoadPageSize+2)
	first := firstSessionByEntityID(ids)
	if err := stg.Set(recordKey(t, stg, first), []byte("{not json")); err != nil {
		t.Fatalf("Set: %v", err)
	}

	got, err := store.list(context.Background())
	var decodeErr *PersistSessionDecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("list over an unreadable record = %v, want *PersistSessionDecodeError", err)
	}
	seen := make(map[string]bool, len(got))
	for _, p := range got {
		seen[p.SessionID] = true
	}
	if len(got) != sessionLoadPageSize+1 || len(seen) != sessionLoadPageSize+1 || seen[first] {
		t.Fatalf("list returned %d sessions (%d distinct) alongside the error, want the %d readable", len(got), len(seen), sessionLoadPageSize+1)
	}
}
