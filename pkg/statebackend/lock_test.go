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
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// memLockStore is a LockStore whose compare-and-swap verbs are atomic under
// one mutex, as the guarded go-qrdb store's are in the store.
type memLockStore struct {
	mu   sync.Mutex
	data map[string][]byte
	// beforeCAD, when set, runs before CompareAndDelete compares.
	beforeCAD func(m *memLockStore, key string)
	err       error
}

func newMemLockStore() *memLockStore {
	return &memLockStore{data: map[string][]byte{}}
}

func (m *memLockStore) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	v, ok := m.data[key]
	if !ok {
		return nil, service.ErrNotFound
	}
	return append([]byte(nil), v...), nil
}

func (m *memLockStore) PutIfAbsent(_ context.Context, key string, value []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return false, m.err
	}
	if _, ok := m.data[key]; ok {
		return false, nil
	}
	m.data[key] = append([]byte(nil), value...)
	return true, nil
}

func (m *memLockStore) CompareAndDelete(_ context.Context, key string, expected []byte) (bool, error) {
	if m.beforeCAD != nil {
		m.beforeCAD(m, key)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return false, m.err
	}
	v, ok := m.data[key]
	if !ok || !bytes.Equal(v, expected) {
		return false, nil
	}
	delete(m.data, key)
	return true, nil
}

func (m *memLockStore) set(key string, value []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = value
}

func TestLock_ReleaseNeedsHeldRecord(t *testing.T) {
	ctx := context.Background()
	l := &locker{store: newMemLockStore()}

	if err := l.release(ctx, "t1", "s", "a"); !errors.Is(err, errLockNotHeld) {
		t.Fatalf("release of no lock: got %v, want ErrLockNotHeld", err)
	}
	if err := l.release(ctx, "t1", "s", ""); !errors.Is(err, errInvalidLockInfo) {
		t.Fatalf("release without an id: got %v, want ErrInvalidLockInfo", err)
	}

	if err := l.acquire(ctx, "t1", "s", &LockInfo{ID: "a", Who: "alice"}); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	var locked *lockedError
	if err := l.release(ctx, "t1", "s", "b"); !errors.As(err, &locked) || locked.Holder == nil || locked.Holder.ID != "a" {
		t.Fatalf("release by another id: got %v, want LockedError naming a", err)
	}
	if err := l.release(ctx, "t1", "s", "a"); err != nil {
		t.Fatalf("release by holder: %v", err)
	}
	if err := l.release(ctx, "t1", "s", "a"); !errors.Is(err, errLockNotHeld) {
		t.Fatalf("second release: got %v, want ErrLockNotHeld", err)
	}
}

func TestLock_ForceReleaseFreesTheHeldLock(t *testing.T) {
	ctx := context.Background()
	l := newLocker(newMemLockStore())
	for _, name := range []string{"s", "other"} {
		if err := l.acquire(ctx, "t1", name, &LockInfo{ID: "a"}); err != nil {
			t.Fatalf("acquire %s: %v", name, err)
		}
	}
	if err := l.forceRelease(ctx, "t1", "s"); err != nil {
		t.Fatalf("force release: %v", err)
	}
	if err := l.admits(ctx, "t1", "s", "a"); !errors.Is(err, errLockNotHeld) {
		t.Fatalf("a write under the released lock: got %v, want errLockNotHeld", err)
	}
	if err := l.acquire(ctx, "t1", "s", &LockInfo{ID: "b"}); err != nil {
		t.Fatalf("acquire after the force release: %v", err)
	}
	var locked *lockedError
	if err := l.acquire(ctx, "t1", "other", &LockInfo{ID: "b"}); !errors.As(err, &locked) || locked.Holder == nil || locked.Holder.ID != "a" {
		t.Fatalf("the force release freed another state's lock: %v", err)
	}
}

func TestLock_ForceReleaseOfNoLockIsNotHeld(t *testing.T) {
	ctx := context.Background()
	store := newMemLockStore()
	l := newLocker(store)
	if err := l.forceRelease(ctx, "t1", "s"); !errors.Is(err, errLockNotHeld) {
		t.Fatalf("force release of no lock: got %v, want errLockNotHeld", err)
	}
	store.err = errors.New("store down")
	if err := l.forceRelease(ctx, "t1", "s"); err == nil || errors.Is(err, errLockNotHeld) {
		t.Fatalf("force release on a failing store: got %v, want the store error", err)
	}
}

func TestLock_HeldAnswersHolder(t *testing.T) {
	ctx := context.Background()
	l := &locker{store: newMemLockStore()}
	if err := l.acquire(ctx, "t1", "s", &LockInfo{ID: "a", Who: "alice", Operation: "OperationTypeApply"}); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	err := l.acquire(ctx, "t1", "s", &LockInfo{ID: "b", Who: "bob"})
	var locked *lockedError
	if !errors.As(err, &locked) || locked.Holder == nil {
		t.Fatalf("second acquire: got %v, want LockedError with holder", err)
	}
	if locked.Holder.ID != "a" || locked.Holder.Who != "alice" || locked.Holder.Operation != "OperationTypeApply" {
		t.Fatalf("holder = %+v, want alice's lock a", locked.Holder)
	}
}

func TestLock_ConcurrentAcquireOneHolds(t *testing.T) {
	ctx := context.Background()
	l := &locker{store: newMemLockStore()}
	const n = 16
	var wins atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := l.acquire(ctx, "t1", "s", &LockInfo{ID: fmt.Sprintf("id-%d", i)})
			var locked *lockedError
			switch {
			case err == nil:
				wins.Add(1)
			case errors.As(err, &locked):
			default:
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("acquire: %v", err)
	}
	if got := wins.Load(); got != 1 {
		t.Fatalf("%d acquires held the lock, want 1", got)
	}
}

func TestLock_KeyCarriesTenantAndName(t *testing.T) {
	ctx := context.Background()
	l := &locker{store: newMemLockStore()}
	if err := l.acquire(ctx, "t1", "s", &LockInfo{ID: "a"}); err != nil {
		t.Fatalf("acquire t1: %v", err)
	}
	if err := l.acquire(ctx, "t2", "s", &LockInfo{ID: "b"}); err != nil {
		t.Fatalf("acquire t2 same name: %v", err)
	}
	if err := l.acquire(ctx, "t1", "s2", &LockInfo{ID: "c"}); err != nil {
		t.Fatalf("acquire t1 other name: %v", err)
	}
	if lockKey("a/b", "c") == lockKey("a", "b/c") {
		t.Fatal("lock keys of different tenant and name pairs collide")
	}
}

func TestLock_ReleaseRaceReportsCurrentHolder(t *testing.T) {
	ctx := context.Background()
	store := newMemLockStore()
	l := &locker{store: store}
	if err := l.acquire(ctx, "t1", "s", &LockInfo{ID: "a"}); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	store.beforeCAD = func(m *memLockStore, key string) {
		m.set(key, []byte(`{"ID":"b"}`))
	}
	err := l.release(ctx, "t1", "s", "a")
	var locked *lockedError
	if !errors.As(err, &locked) || locked.Holder == nil || locked.Holder.ID != "b" {
		t.Fatalf("release across a swap: got %v, want LockedError naming b", err)
	}
}

func TestLock_StoreErrorPropagates(t *testing.T) {
	ctx := context.Background()
	store := newMemLockStore()
	store.err = errors.New("store down")
	l := &locker{store: store}
	if err := l.acquire(ctx, "t1", "s", &LockInfo{ID: "a"}); err == nil || errors.Is(err, errLockNotHeld) {
		t.Fatalf("acquire on failing store: got %v, want store error", err)
	}
	if err := l.release(ctx, "t1", "s", "a"); err == nil || errors.Is(err, errLockNotHeld) {
		t.Fatalf("release on failing store: got %v, want store error", err)
	}
}

func TestLock_ParseLockInfo(t *testing.T) {
	if _, err := parseLockInfo([]byte(`not json`)); !errors.Is(err, errInvalidLockInfo) {
		t.Fatalf("bad json: got %v", err)
	}
	if _, err := parseLockInfo([]byte(`{"Who":"x"}`)); !errors.Is(err, errInvalidLockInfo) {
		t.Fatalf("no ID: got %v", err)
	}
	info, err := parseLockInfo([]byte(`{"ID":"a","Operation":"op","Info":"i","Who":"w","Version":"1.9.0","Created":"2026-01-01T00:00:00Z","Path":"p"}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	want := LockInfo{ID: "a", Operation: "op", Info: "i", Who: "w", Version: "1.9.0", Created: "2026-01-01T00:00:00Z", Path: "p"}
	if *info != want {
		t.Fatalf("info = %+v, want %+v", *info, want)
	}
}
