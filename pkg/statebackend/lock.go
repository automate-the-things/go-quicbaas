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
	"context"
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// lockKeyPrefix is the KV namespace of state lock records.
const lockKeyPrefix = "statebackend/lock/"

// acquireAttempts bounds the retries of Acquire when the holder's record
// vanishes between the failed insert and the read of the holder.
const acquireAttempts = 3

// LockStore is the compare-and-swap KV store that arbitrates state locks.
// The server's guarded go-qrdb store satisfies it; the arbitration happens
// in the store, not in this process. Get returns an error for which
// service.IsNotFound reports true when the key does not exist.
type LockStore interface {
	Get(ctx context.Context, key string) ([]byte, error)
	PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
	CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error)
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

// ParseLockInfo decodes a lock info body. It returns ErrInvalidLockInfo
// when the body is not a JSON object or carries no ID.
func ParseLockInfo(body []byte) (*LockInfo, error) {
	var info LockInfo
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidLockInfo, err)
	}
	if info.ID == "" {
		return nil, fmt.Errorf("%w: no ID", ErrInvalidLockInfo)
	}
	return &info, nil
}

// locker takes, reads and releases state locks in a LockStore.
type locker struct {
	store LockStore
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
			return &LockedError{Holder: held}
		}
	}
	return &LockedError{}
}

// release frees the lock of a state. An empty id releases whatever lock is
// held, which is what a force-unlock sends; otherwise id must be the
// holder's, or release returns a *LockedError naming the holder. It returns
// ErrLockNotHeld when no lock is held.
func (l *locker) release(ctx context.Context, tenant, name, id string) error {
	held, raw, err := l.holder(ctx, tenant, name)
	if err != nil {
		return err
	}
	if held == nil {
		return ErrLockNotHeld
	}
	if id != "" && id != held.ID {
		return &LockedError{Holder: held}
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
			return ErrLockNotHeld
		}
		return &LockedError{Holder: now}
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
			return ErrLockNotHeld
		}
		return nil
	}
	if id != held.ID {
		return &LockedError{Holder: held}
	}
	return nil
}
