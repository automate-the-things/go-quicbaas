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

package statebackend

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// lockKeyPrefix is the KV namespace of state lock records.
const lockKeyPrefix = "statebackend/lock/"

// acquireAttempts bounds the retries of Acquire when the holder's record
// vanishes between the failed insert and the read of the holder.
const acquireAttempts = 3

// LockStore is the compare-and-swap KV store that arbitrates state locks.
// A handler's is always NewCatalogLockStore's, over the catalog's KV; the
// arbitration happens in the store, not in this process. Get returns an error for which
// service.IsNotFound reports true when the key does not exist.
type LockStore interface {
	Get(ctx context.Context, key string) ([]byte, error)
	PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
	CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error)
}

// NewCatalogLockStore returns the LockStore whose records live in kv, the
// KV that the object service's catalog runs on. It is the store a handler
// must use: a state write's catalog transaction is conditional on the write
// guard's record (catalog.WithCommitExpectation), which only a record in
// the catalog's own KV can be.
func NewCatalogLockStore(kv catalog.KV) (LockStore, error) {
	rs, err := catalog.NewKVRecordStore(kv)
	if err != nil {
		return nil, err
	}
	return catalogLockStore{rs}, nil
}

// catalogLockStore is a LockStore over a catalog.KVRecordStore.
type catalogLockStore struct {
	*catalog.KVRecordStore
}

// Get returns the record under key; a missing one is a not-found error.
func (c catalogLockStore) Get(ctx context.Context, key string) ([]byte, error) {
	v, err := c.KVRecordStore.Get(ctx, key)
	if err != nil {
		var nf *catalog.KVKeyNotFoundError
		if errors.As(err, &nf) {
			return nil, api.NewNotFoundWithCauseError("statebackend.LockStore", "lock record", err)
		}
		return nil, err
	}
	return v, nil
}

// LockInfo is the lock info the OpenTofu http backend sends with LOCK and
// UNLOCK, and the body of a 423 answer naming the holder.
type LockInfo struct {
	ID        string `json:"ID"`
	Operation string `json:"Operation"`
	Info      string `json:"Info"`
	Who       string `json:"Who"`
	Version   string `json:"Version"`
	Created   string `json:"Created"`
	Path      string `json:"Path"`
}

// parseLockInfo decodes a lock info body. It returns ErrInvalidLockInfo
// when the body is not a JSON object or carries no ID.
func parseLockInfo(body []byte) (*LockInfo, error) {
	var info LockInfo
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, fmt.Errorf("%w: %w", errInvalidLockInfo, err)
	}
	if info.ID == "" {
		return nil, fmt.Errorf("%w: no ID", errInvalidLockInfo)
	}
	return &info, nil
}

// Write guard timings. A guard holder's work runs under guardWorkLimit, half
// of guardTTL, so it ends long before another handler may clear the guard as
// expired; the margin absorbs clock skew between nodes.
const (
	// guardKeyPrefix is the KV namespace of state write guards.
	guardKeyPrefix = "statebackend/guard/"
	// defaultGuardTTL is how long a write guard stands before another
	// handler may clear it as abandoned.
	defaultGuardTTL = 2 * time.Minute
	// defaultGuardWait bounds how long a request waits for a busy guard.
	defaultGuardWait = 30 * time.Second
	// defaultGuardPoll is the pause between attempts on a busy guard.
	defaultGuardPoll = 25 * time.Millisecond
	// defaultGuardRelease bounds the release of a guard; a release that
	// does not finish in time leaves the guard to expire.
	defaultGuardRelease = 5 * time.Second
)

// locker takes, reads and releases state locks in a LockStore, and orders a
// state's mutations against its lock transitions with a write guard in the
// same store.
type locker struct {
	store LockStore
	now   func() time.Time
	ttl   time.Duration
	wait  time.Duration
	poll  time.Duration
	// releaseLimit bounds the store call that releases a guard.
	releaseLimit time.Duration
}

// newLocker returns a locker over store with the default guard timings.
func newLocker(store LockStore) *locker {
	return &locker{store: store, now: time.Now, ttl: defaultGuardTTL, wait: defaultGuardWait, poll: defaultGuardPoll, releaseLimit: defaultGuardRelease}
}

// guardRecord is the value of a write guard: the holder's random token, so
// that only the holder releases it, and when it may be cleared as abandoned.
type guardRecord struct {
	Token   string `json:"Token"`
	Expires int64  `json:"Expires"`
}

// guardKey is the record key of a state's write guard.
func guardKey(tenant, name string) string {
	return guardKeyPrefix + url.PathEscape(tenant) + "/" + url.PathEscape(name)
}

// serialize runs fn while it holds the state's write guard. Every mutation
// of a state (POST, DELETE) and every lock transition (LOCK, UNLOCK) runs
// under it, on whichever node serves it, so a write's lock check and its
// commit are one step that no lock transition can fall between: a LOCK that
// returns has seen every write admitted before it. fn runs under a deadline
// of half the guard's TTL; the guard is released when fn returns, even when
// the request is canceled, by a store call bounded by l.releaseLimit.
func (l *locker) serialize(ctx context.Context, tenant, name string, fn func(ctx context.Context) error) error {
	key := guardKey(tenant, name)
	record, err := l.takeGuard(ctx, key)
	if err != nil {
		return err
	}
	defer func() {
		// The release outlives a canceled request but not its own limit: a
		// store that does not answer leaves the guard to expire.
		relCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), l.releaseLimit)
		defer cancel()
		_, _ = l.store.CompareAndDelete(relCtx, key, record)
	}()
	var held guardRecord
	if err := json.Unmarshal(record, &held); err != nil {
		return fmt.Errorf("statebackend: decode write guard: %w", err)
	}
	workCtx, cancel := context.WithTimeout(ctx, l.ttl/2)
	defer cancel()
	workCtx = context.WithValue(workCtx, guardHoldKey{}, &guardHold{key: key, record: record, expires: held.Expires})
	// The guard's record is a condition of every catalog write fn makes:
	// the write's own transaction commits only while the store still
	// holds this holder's record, so a guard lost after the fence and
	// before the commit changes nothing (the store is the catalog's KV,
	// NewCatalogLockStore).
	workCtx = catalog.WithCommitExpectation(workCtx, key, record)
	return fn(workCtx)
}

// guardHoldKey is the context key of the write guard a serialize call holds.
type guardHoldKey struct{}

// guardHold is the write guard a serialize call took: its key, the record
// it stored, whose random token is the guard's generation, and its expiry.
type guardHold struct {
	key     string
	record  []byte
	expires int64
}

// fence reports whether the write guard that ctx's serialize call took still
// stands, and is called at commit time, just before a state is written: the
// guard must not have expired, and the store must still hold this holder's
// record, which no later holder's can equal. A holder whose guard expired,
// and was cleared by another request, gets errGuardLost and writes nothing.
func (l *locker) fence(ctx context.Context) error {
	hold, _ := ctx.Value(guardHoldKey{}).(*guardHold)
	if hold == nil {
		return fmt.Errorf("%w: no write guard held", errGuardLost)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.now().UnixNano() >= hold.expires {
		return fmt.Errorf("%w: expired", errGuardLost)
	}
	cur, err := l.store.Get(ctx, hold.key)
	if err != nil {
		if service.IsNotFound(err) {
			return fmt.Errorf("%w: cleared", errGuardLost)
		}
		return fmt.Errorf("statebackend: read write guard: %w", err)
	}
	if !bytes.Equal(cur, hold.record) {
		return fmt.Errorf("%w: taken by another request", errGuardLost)
	}
	return nil
}

// takeGuard takes the write guard at key, waiting up to l.wait, counted from
// its start, while another request holds it or the store does not answer,
// and returns the record it stored. A guard past its
// expiry, or one that does not decode, is cleared and taken.
func (l *locker) takeGuard(ctx context.Context, key string) ([]byte, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, fmt.Errorf("statebackend: guard token: %w", err)
	}
	token := hex.EncodeToString(nonce[:])
	// One deadline, from the start, bounds every store call, retry and
	// pause below.
	waitCtx, cancel := context.WithTimeout(ctx, l.wait)
	defer cancel()
	deadline := l.now().Add(l.wait)
	// timedOut maps an end of waitCtx to the caller's own error, when its
	// context ended, or to errGuardBusy, when the wait limit did.
	timedOut := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return errGuardBusy
	}
	for {
		if waitCtx.Err() != nil {
			return nil, timedOut()
		}
		record, err := json.Marshal(guardRecord{Token: token, Expires: l.now().Add(l.ttl).UnixNano()})
		if err != nil {
			return nil, fmt.Errorf("statebackend: encode write guard: %w", err)
		}
		ok, err := l.store.PutIfAbsent(waitCtx, key, record)
		if err != nil {
			if waitCtx.Err() != nil {
				return nil, timedOut()
			}
			return nil, fmt.Errorf("statebackend: take write guard: %w", err)
		}
		if ok {
			return record, nil
		}
		held, err := l.store.Get(waitCtx, key)
		if err != nil {
			if service.IsNotFound(err) {
				continue // released since the insert failed: try again
			}
			if waitCtx.Err() != nil {
				return nil, timedOut()
			}
			return nil, fmt.Errorf("statebackend: read write guard: %w", err)
		}
		var cur guardRecord
		if json.Unmarshal(held, &cur) != nil || l.now().UnixNano() >= cur.Expires {
			if _, err := l.store.CompareAndDelete(waitCtx, key, held); err != nil {
				if waitCtx.Err() != nil {
					return nil, timedOut()
				}
				return nil, fmt.Errorf("statebackend: clear write guard: %w", err)
			}
			continue
		}
		if !l.now().Before(deadline) {
			return nil, errGuardBusy
		}
		timer := time.NewTimer(l.poll)
		select {
		case <-waitCtx.Done():
			timer.Stop()
			return nil, timedOut()
		case <-timer.C:
		}
	}
}

// lockKey is the record key of a state's lock: it carries the tenant and the
// state name, each escaped so that neither can forge the other.
func lockKey(tenant, name string) string {
	return lockKeyPrefix + url.PathEscape(tenant) + "/" + url.PathEscape(name)
}

// holder returns the lock record of a state and its raw bytes, or nil when
// no lock is held.
func (l *locker) holder(ctx context.Context, tenant, name string) (*LockInfo, []byte, error) {
	raw, err := l.store.Get(ctx, lockKey(tenant, name))
	if err != nil {
		if service.IsNotFound(err) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("statebackend: read lock: %w", err)
	}
	var info LockInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return nil, nil, fmt.Errorf("statebackend: decode lock record: %w", err)
	}
	return &info, raw, nil
}

// acquire takes the lock of a state for info. When another lock holds it,
// acquire returns a *LockedError naming the holder.
func (l *locker) acquire(ctx context.Context, tenant, name string, info *LockInfo) error {
	record, err := json.Marshal(info)
	if err != nil {
		return fmt.Errorf("statebackend: encode lock record: %w", err)
	}
	key := lockKey(tenant, name)
	for range acquireAttempts {
		ok, err := l.store.PutIfAbsent(ctx, key, record)
		if err != nil {
			return fmt.Errorf("statebackend: take lock: %w", err)
		}
		if ok {
			return nil
		}
		held, _, err := l.holder(ctx, tenant, name)
		if err != nil {
			return err
		}
		if held != nil {
			return &lockedError{Holder: held}
		}
	}
	return &lockedError{}
}

// release frees the lock of a state. id must be the holder's, or release
// returns a *LockedError naming the holder; an empty id is invalid lock
// info, never a forced release. It returns ErrLockNotHeld when no lock is
// held.
func (l *locker) release(ctx context.Context, tenant, name, id string) error {
	if id == "" {
		return fmt.Errorf("%w: no ID", errInvalidLockInfo)
	}
	return l.releaseHeld(ctx, tenant, name, func(held *LockInfo) bool { return held.ID == id })
}

// forceRelease frees the lock a state holds, whoever took it. It returns
// ErrLockNotHeld when no lock is held.
func (l *locker) forceRelease(ctx context.Context, tenant, name string) error {
	return l.releaseHeld(ctx, tenant, name, func(*LockInfo) bool { return true })
}

// releaseHeld deletes the lock record of a state when may admits its holder,
// comparing the record with the bytes read. It returns a *LockedError naming
// the holder when may refuses it or another lock took the record's place,
// and ErrLockNotHeld when no lock is held.
func (l *locker) releaseHeld(ctx context.Context, tenant, name string, may func(held *LockInfo) bool) error {
	held, raw, err := l.holder(ctx, tenant, name)
	if err != nil {
		return err
	}
	if held == nil {
		return errLockNotHeld
	}
	if !may(held) {
		return &lockedError{Holder: held}
	}
	ok, err := l.store.CompareAndDelete(ctx, lockKey(tenant, name), raw)
	if err != nil {
		return fmt.Errorf("statebackend: release lock: %w", err)
	}
	if !ok {
		// The record changed after it was read: report the current holder.
		now, _, err := l.holder(ctx, tenant, name)
		if err != nil {
			return err
		}
		if now == nil {
			return errLockNotHeld
		}
		return &lockedError{Holder: now}
	}
	return nil
}

// admits reports whether a write naming lock id may proceed: when a lock is
// held, id must be the holder's (*LockedError otherwise); when none is held,
// a write naming an id has lost its lock (ErrLockNotHeld) and a write naming
// none proceeds.
func (l *locker) admits(ctx context.Context, tenant, name, id string) error {
	held, _, err := l.holder(ctx, tenant, name)
	if err != nil {
		return err
	}
	if held == nil {
		if id != "" {
			return errLockNotHeld
		}
		return nil
	}
	if id != held.ID {
		return &lockedError{Holder: held}
	}
	return nil
}
