package fleet

import (
	"bytes"
	"context"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"sync"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbstorage "github.com/jeremyhahn/go-qrdb/sdk/go/storage"
)

// sessionEntityType is the DAO entity type of a node's persisted session
// records. The DAO owns the key layout under it.
const sessionEntityType = "fleet_sessions"

// sessionLoadPageSize is the page size LoadPersistedSessions reads with.
const sessionLoadPageSize = 100

// sessionRecord is the tagged entity a persisted session is stored as. Its
// entity ID is derived from the session ID (sessionEntityID), so a record is
// found, replaced and removed by session ID without an index.
type sessionRecord struct {
	ID            uint64    `json:"id"`
	SessionID     string    `json:"session_id"`
	TenantID      string    `json:"tenant_id"`
	Backend       string    `json:"backend"`
	WorkspacePath string    `json:"workspace_path"`
	CreatedAt     time.Time `json:"created_at"`
}

// EntityID implements the DAO entity contract.
func (s *sessionRecord) EntityID() uint64 { return s.ID }

// SetEntityID implements the DAO entity contract.
func (s *sessionRecord) SetEntityID(id uint64) { s.ID = id }

func (s *sessionRecord) persisted() PersistedSession {
	return PersistedSession{
		SessionID:     s.SessionID,
		TenantID:      s.TenantID,
		Backend:       s.Backend,
		WorkspacePath: s.WorkspacePath,
		CreatedAt:     s.CreatedAt,
	}
}

// sessionEntityID maps a session ID to its record's entity ID: FNV-1a 64 of
// the ID, never 0 (the DAO reads 0 as "not yet persisted").
func sessionEntityID(sessionID string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(sessionID))
	if id := h.Sum64(); id != 0 {
		return id
	}
	return 1
}

// SessionIDCollisionError reports that a session's record slot is held by a
// different session whose ID hashes to the same entity ID. The write is
// refused rather than overwriting the other session's record.
type SessionIDCollisionError struct {
	SessionID string
	HeldBy    string
}

func (e *SessionIDCollisionError) Error() string {
	return fmt.Sprintf("agent runtime: persisted session %q collides with persisted session %q", e.SessionID, e.HeldBy)
}

// sessionStore is the node's persisted session records, read and written
// through a go-qrdb GenericDAO over go-qrdb's file storage engine.
type sessionStore struct {
	dao qrdbsdk.GenericDAO[*sessionRecord]
	// kv is the key-value store under dao; list reads its scan read error.
	kv *storageKVStore
	// mu makes the ownership check and the write that follows it one step,
	// and keeps the records still while list reads its pages: the DAO's only
	// guarded write is SaveIfAbsent, so a record could otherwise be stored
	// or deleted between the check and the write, or between two pages.
	mu sync.Mutex
}

// openSessionStore opens the session records rooted at dir.
func openSessionStore(dir string) (*sessionStore, error) {
	stg, err := qrdbstorage.NewFileStorage(dir)
	if err != nil {
		return nil, &PersistSessionIOError{Op: "open-store", Path: dir, Err: err}
	}
	kv := newStorageKVStore(stg)
	d, err := qrdbsdk.NewDAO(kv, sessionEntityType, func() *sessionRecord { return &sessionRecord{} })
	if err != nil {
		_ = stg.Close()
		return nil, &PersistSessionIOError{Op: "open-dao", Path: dir, Err: err}
	}
	return &sessionStore{dao: d, kv: kv}, nil
}

// put stores rec. A record already held by the same session is replaced; a
// slot held by another session is refused with *SessionIDCollisionError.
func (s *sessionStore) put(ctx context.Context, rec *sessionRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec.ID = sessionEntityID(rec.SessionID)
	stored, err := s.dao.SaveIfAbsent(ctx, rec)
	if err != nil {
		return &PersistSessionIOError{Op: "save", Path: rec.SessionID, Err: err}
	}
	if stored {
		return nil
	}
	held, err := s.dao.Get(ctx, rec.ID)
	if err != nil {
		return &PersistSessionIOError{Op: "get", Path: rec.SessionID, Err: err}
	}
	if held.SessionID != rec.SessionID {
		return &SessionIDCollisionError{SessionID: rec.SessionID, HeldBy: held.SessionID}
	}
	if err := s.dao.Save(ctx, rec); err != nil {
		return &PersistSessionIOError{Op: "save", Path: rec.SessionID, Err: err}
	}
	return nil
}

// remove deletes the record of sessionID. A missing record, or a slot held
// by another session, is left as it is.
func (s *sessionStore) remove(ctx context.Context, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := sessionEntityID(sessionID)
	held, err := s.dao.Get(ctx, id)
	if err != nil {
		if qrdbsdk.IsDAONotFound(err) {
			return nil
		}
		return &PersistSessionIOError{Op: "get", Path: sessionID, Err: err}
	}
	if held.SessionID != sessionID {
		return nil
	}
	if err := s.dao.Delete(ctx, held); err != nil {
		return &PersistSessionIOError{Op: "delete", Path: sessionID, Err: err}
	}
	return nil
}

// list returns every record, page by page. A page that fails, and a record
// that cannot be read or decoded, both return the readable records with
// *PersistSessionDecodeError, which wraps the cause.
func (s *sessionStore) list(ctx context.Context) ([]PersistedSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []PersistedSession
	seen := make(map[string]bool)
	total := 0
	q := qrdbsdk.PageQuery{Page: 1, PageSize: sessionLoadPageSize}
	err := s.dao.ForEachPage(ctx, q, func(page qrdbsdk.PageResult[*sessionRecord]) error {
		// A record the DAO cannot decode is not counted towards its page but
		// is counted in the next page's offset, so the next page can return
		// a record again; it is kept once.
		for _, rec := range page.Entities {
			if seen[rec.SessionID] {
				continue
			}
			seen[rec.SessionID] = true
			out = append(out, rec.persisted())
		}
		if page.Total > total {
			total = page.Total
		}
		return nil
	})
	if err != nil {
		return out, &PersistSessionDecodeError{Path: sessionEntityType, Err: err}
	}
	// The DAO's pages leave out a record they cannot decode but count it in
	// Total; the shortfall is reported, not lost.
	if unreadable := total - len(out); unreadable > 0 {
		cause := fmt.Errorf("%d of %d records unreadable", unreadable, total)
		if s.kv != nil {
			if readErr := s.kv.lastScanReadErr(); readErr != nil {
				cause = fmt.Errorf("%d of %d records unreadable: %w", unreadable, total, readErr)
			}
		}
		return out, &PersistSessionDecodeError{Path: sessionEntityType, Err: cause}
	}
	return out, nil
}

// storageKVStore presents a go-qrdb storage engine as the KVStore a
// GenericDAO reads and writes. It keeps no secondary indexes (the session
// entity declares none), and its conditional writes are atomic within the
// process, which the node's work-directory lock makes the only writer.
type storageKVStore struct {
	mu  sync.Mutex
	stg qrdbstorage.Storage
	// scanReadErr is the first value the last Scan could not read, wrapped
	// with its key; nil when that scan read every value.
	scanReadErr error
}

// lastScanReadErr returns the first value the last Scan could not read.
func (k *storageKVStore) lastScanReadErr() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.scanReadErr
}

func newStorageKVStore(stg qrdbstorage.Storage) *storageKVStore {
	return &storageKVStore{stg: stg}
}

func (k *storageKVStore) Put(ctx context.Context, key string, value []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stg.Set([]byte(key), value)
}

func (k *storageKVStore) Get(ctx context.Context, key string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stg.Get([]byte(key))
}

func (k *storageKVStore) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stg.Delete([]byte(key))
}

func (k *storageKVStore) Exists(ctx context.Context, key string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stg.Exists([]byte(key))
}

func (k *storageKVStore) List(ctx context.Context, prefix string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.listLocked(prefix)
}

func (k *storageKVStore) listLocked(prefix string) ([]string, error) {
	raw, err := k.stg.List([]byte(prefix))
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(raw))
	for _, key := range raw {
		if s := string(key); strings.HasPrefix(s, prefix) {
			keys = append(keys, s)
		}
	}
	sort.Strings(keys)
	return keys, nil
}

// Scan calls fn for each pair under prefix in ascending key order. The pairs
// are read under the lock and fn runs after it is released, so fn may call
// back into the store. A value that cannot be read is passed as nil and the
// first such error is kept (lastScanReadErr): the DAO counts that record and
// cannot decode it, so the caller sees it as unreadable beside the readable
// ones instead of losing every record to one bad file.
func (k *storageKVStore) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	type pair struct {
		key   string
		value []byte
	}
	k.mu.Lock()
	k.scanReadErr = nil
	keys, err := k.listLocked(prefix)
	if err != nil {
		k.mu.Unlock()
		return err
	}
	pairs := make([]pair, 0, len(keys))
	for _, key := range keys {
		value, getErr := k.stg.Get([]byte(key))
		if getErr != nil {
			if k.scanReadErr == nil {
				k.scanReadErr = fmt.Errorf("read %q: %w", key, getErr)
			}
			pairs = append(pairs, pair{key: key})
			continue
		}
		if value != nil {
			pairs = append(pairs, pair{key: key, value: value})
		}
	}
	k.mu.Unlock()
	for _, p := range pairs {
		if err := fn(p.key, p.value); err != nil {
			return err
		}
	}
	return nil
}

func (k *storageKVStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	exists, err := k.stg.Exists([]byte(key))
	if err != nil || exists {
		return false, err
	}
	if err := k.stg.Set([]byte(key), value); err != nil {
		return false, err
	}
	return true, nil
}

func (k *storageKVStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	current, err := k.stg.Get([]byte(key))
	if err != nil || current == nil || !bytes.Equal(current, expected) {
		return false, err
	}
	if err := k.stg.Set([]byte(key), next); err != nil {
		return false, err
	}
	return true, nil
}

func (k *storageKVStore) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	current, err := k.stg.Get([]byte(key))
	if err != nil || current == nil || !bytes.Equal(current, expected) {
		return false, err
	}
	if err := k.stg.Delete([]byte(key)); err != nil {
		return false, err
	}
	return true, nil
}

// RegisterEntityIndexes accepts an entity with no indexes and refuses one
// with any: this store keeps none, and silently accepting a declaration it
// will not maintain would make every index query return nothing.
func (k *storageKVStore) RegisterEntityIndexes(entityType string, indexes []qrdbsdk.EntityIndex) error {
	if len(indexes) == 0 {
		return nil
	}
	return fmt.Errorf("register indexes for %q: %w", entityType, qrdbsdk.ErrKVIndexUnsupported)
}

func (k *storageKVStore) QueryIndex(context.Context, string, []byte) ([][]byte, error) {
	return nil, qrdbsdk.ErrKVIndexUnsupported
}

func (k *storageKVStore) ScanIndex(context.Context, string, []byte, []byte) (map[string][][]byte, error) {
	return nil, qrdbsdk.ErrKVIndexUnsupported
}

func (k *storageKVStore) QueryCompoundIndex(context.Context, string, [][]byte) ([][]byte, error) {
	return nil, qrdbsdk.ErrKVIndexUnsupported
}

func (k *storageKVStore) ScanCompoundIndex(context.Context, string, [][]byte, []byte, []byte) (map[string][][]byte, error) {
	return nil, qrdbsdk.ErrKVIndexUnsupported
}

var (
	_ qrdbsdk.KVStore       = (*storageKVStore)(nil)
	_ qrdbsdk.AtomicKVStore = (*storageKVStore)(nil)
)
