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
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// pausingObjects pauses the next PutObject after it is entered, until
// release is closed, as a slow commit would.
type pausingObjects struct {
	*memObjects
	entered chan struct{}
	release chan struct{}
}

func (o *pausingObjects) PutObject(ctx context.Context, req *service.PutObjectRequest) (*service.PutObjectResponse, error) {
	close(o.entered)
	<-o.release
	return o.memObjects.PutObject(ctx, req)
}

// newNodeHandler is one node's handler over shared stores, as two nodes of a
// cluster serve the same object store and go-qrdb.
func newNodeHandler(t *testing.T, objects service.ObjectStorageService, locks LockStore) *handler {
	t.Helper()
	h, err := NewHandler(Config{Objects: objects, Locks: locks, Tenant: headerTenant, Name: headerName})
	if err != nil {
		t.Fatal(err)
	}
	return h.(*handler)
}

func serve(h http.Handler, method, query string, body io.Reader) *httptest.ResponseRecorder {
	target := "/api/v1/state/prod"
	if query != "" {
		target += "?" + query
	}
	req := httptest.NewRequest(method, target, body)
	req.Header.Set(tenantHeader, "t1")
	req.Header.Set(nameHeader, "prod")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestHandler_LockWaitsForAdmittedPost: a POST admitted while the state is
// unlocked pauses in its commit while a second handler takes the lock. The
// LOCK does not return until the POST has committed, so the apply that holds
// the lock reads the POST's state, never one the POST overwrites later
// (#3728).
func TestHandler_LockWaitsForAdmittedPost(t *testing.T) {
	mem := newMemObjects()
	objects := &pausingObjects{memObjects: mem, entered: make(chan struct{}), release: make(chan struct{})}
	locks := newMemLockStore()
	nodeA := newNodeHandler(t, objects, locks)
	nodeB := newNodeHandler(t, mem, locks)
	nodeB.locks.poll = time.Millisecond

	state := []byte(`{"serial":2}`)
	postDone := make(chan *httptest.ResponseRecorder)
	go func() { postDone <- serve(nodeA, http.MethodPost, "", bytes.NewReader(state)) }()
	<-objects.entered

	lockDone := make(chan *httptest.ResponseRecorder)
	go func() {
		lockDone <- serve(nodeB, methodLock, "", bytes.NewReader(lockBody(t, LockInfo{ID: "b"})))
	}()
	select {
	case rec := <-lockDone:
		t.Fatalf("LOCK returned %d while an admitted POST was still committing", rec.Code)
	case <-time.After(100 * time.Millisecond):
	}

	close(objects.release)
	wantStatus(t, <-postDone, http.StatusOK, "POST")
	wantStatus(t, <-lockDone, http.StatusOK, "LOCK after the POST committed")

	rec := serve(nodeB, http.MethodGet, "", nil)
	wantStatus(t, rec, http.StatusOK, "GET under the lock")
	if !bytes.Equal(rec.Body.Bytes(), state) {
		t.Fatalf("GET under the lock read %q, want the POST's %q", rec.Body.Bytes(), state)
	}
}

// stallReader blocks its first Read until release is closed.
type stallReader struct {
	started chan struct{}
	release chan struct{}
	r       io.Reader
	once    bool
}

func (s *stallReader) Read(p []byte) (int, error) {
	if !s.once {
		s.once = true
		close(s.started)
		<-s.release
	}
	return s.r.Read(p)
}

// TestHandler_StalledPostBodyLosesToLock: a POST without a lock id that
// stalls in its body while another apply takes the lock is refused with 423
// when the body arrives, and the state is unchanged.
func TestHandler_StalledPostBodyLosesToLock(t *testing.T) {
	objects := newMemObjects()
	locks := newMemLockStore()
	nodeA := newNodeHandler(t, objects, locks)
	nodeB := newNodeHandler(t, objects, locks)

	body := &stallReader{started: make(chan struct{}), release: make(chan struct{}), r: bytes.NewReader([]byte(`{"serial":9}`))}
	postDone := make(chan *httptest.ResponseRecorder)
	go func() { postDone <- serve(nodeA, http.MethodPost, "", body) }()
	<-body.started

	wantStatus(t, serve(nodeB, methodLock, "", bytes.NewReader(lockBody(t, LockInfo{ID: "b"}))), http.StatusOK, "LOCK")
	close(body.release)
	rec := <-postDone
	wantHolder(t, rec, "b")
	if len(objects.puts) != 0 {
		t.Fatalf("the refused POST wrote the state")
	}
}

// TestLock_GuardBusyAnswers503: a request that waits out a live guard held
// by another request is refused as unavailable and changes nothing.
func TestLock_GuardBusyAnswers503(t *testing.T) {
	locks := newMemLockStore()
	h := newNodeHandler(t, newMemObjects(), locks)
	h.locks.wait = 20 * time.Millisecond
	h.locks.poll = time.Millisecond
	live, _ := json.Marshal(guardRecord{Token: "other", Expires: time.Now().Add(time.Hour).UnixNano()})
	locks.set(guardKey("t1", "prod"), live)

	wantStatus(t, serve(h, methodLock, "", bytes.NewReader(lockBody(t, LockInfo{ID: "a"}))), http.StatusServiceUnavailable, "LOCK on a busy guard")
	if _, err := locks.Get(context.Background(), lockKey("t1", "prod")); !service.IsNotFound(err) {
		t.Fatalf("LOCK on a busy guard took the lock: %v", err)
	}
}

// TestLock_ExpiredGuardIsCleared: a guard left by a request that died is
// cleared once it expires, and the guard is released after use.
func TestLock_ExpiredGuardIsCleared(t *testing.T) {
	locks := newMemLockStore()
	h := newNodeHandler(t, newMemObjects(), locks)
	h.locks.wait = 20 * time.Millisecond
	for name, stale := range map[string][]byte{
		"expired": func() []byte {
			b, _ := json.Marshal(guardRecord{Token: "dead", Expires: time.Now().Add(-time.Second).UnixNano()})
			return b
		}(),
		"corrupt": []byte("not json"),
	} {
		locks.set(guardKey("t1", "prod"), stale)
		wantStatus(t, serve(h, http.MethodPost, "", bytes.NewReader([]byte(`{}`))), http.StatusOK, "POST over a "+name+" guard")
		if _, err := locks.Get(context.Background(), guardKey("t1", "prod")); !service.IsNotFound(err) {
			t.Fatalf("%s: the guard was not released after the POST: %v", name, err)
		}
	}
}

// TestLock_GuardKeyDistinctFromLockKey: the guard and the lock are separate
// records.
func TestLock_GuardKeyDistinctFromLockKey(t *testing.T) {
	if guardKey("t1", "prod") == lockKey("t1", "prod") {
		t.Fatal("the write guard shares the lock's record")
	}
}

// pausingLockStore pauses after the first read of key returns, until release
// is closed, as a holder stalled between its lock check and its commit
// would.
type pausingLockStore struct {
	*memLockStore
	key     string
	entered chan struct{}
	release chan struct{}
	paused  bool
}

func (s *pausingLockStore) Get(ctx context.Context, key string) ([]byte, error) {
	v, err := s.memLockStore.Get(ctx, key)
	if key == s.key && !s.paused {
		s.paused = true
		close(s.entered)
		<-s.release
	}
	return v, err
}

// TestLock_ExpiredGuardHolderCannotCommit: a POST admitted under its own
// lock stalls past its guard's expiry; another node clears the expired
// guard, the stale lock is released and a new apply takes the lock. When the
// stalled POST resumes, its commit is refused and the state is unchanged.
func TestLock_ExpiredGuardHolderCannotCommit(t *testing.T) {
	objects := newMemObjects()
	mem := newMemLockStore()
	stalling := &pausingLockStore{memLockStore: mem, key: lockKey("t1", "prod"), entered: make(chan struct{}), release: make(chan struct{})}
	nodeA := newNodeHandler(t, objects, stalling)
	nodeB := newNodeHandler(t, objects, mem)
	// nodeB's clock is past the guard's expiry: nodeA's guard is abandoned.
	nodeB.locks.now = func() time.Time { return time.Now().Add(2 * defaultGuardTTL) }

	if err := nodeB.locks.acquire(context.Background(), "t1", "prod", &LockInfo{ID: "a"}); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	postDone := make(chan *httptest.ResponseRecorder)
	go func() {
		postDone <- serve(nodeA, http.MethodPost, lockIDParam+"=a", bytes.NewReader([]byte(`{"serial":1}`)))
	}()
	<-stalling.entered

	wantStatus(t, serve(nodeB, methodUnlock, "", bytes.NewReader(lockBody(t, LockInfo{ID: "a"}))), http.StatusOK, "UNLOCK of the stale lock")
	wantStatus(t, serve(nodeB, methodLock, "", bytes.NewReader(lockBody(t, LockInfo{ID: "b"}))), http.StatusOK, "LOCK by the new holder")
	close(stalling.release)

	rec := <-postDone
	if rec.Code == http.StatusOK {
		t.Fatal("the POST whose guard expired committed after another apply took the lock")
	}
	if len(objects.puts) != 0 {
		t.Fatalf("the refused POST wrote the state")
	}
}

// TestLock_GuardLostDuringPutDoesNotCommit: a POST whose guard is fenced
// before its object write starts loses the guard while the write runs:
// another node clears it as expired and a new apply takes the lock. The
// commit-time check refuses the POST's catalog commit, so the state is
// unchanged (#3759).
func TestLock_GuardLostDuringPutDoesNotCommit(t *testing.T) {
	mem := newMemObjects()
	objects := &pausingObjects{memObjects: mem, entered: make(chan struct{}), release: make(chan struct{})}
	locks := newMemLockStore()
	nodeA := newNodeHandler(t, objects, locks)
	nodeB := newNodeHandler(t, mem, locks)
	// nodeB's clock is past the guard's expiry: nodeA's guard is abandoned.
	nodeB.locks.now = func() time.Time { return time.Now().Add(2 * defaultGuardTTL) }

	wantStatus(t, serve(nodeB, methodLock, "", bytes.NewReader(lockBody(t, LockInfo{ID: "a"}))), http.StatusOK, "LOCK by a")
	postDone := make(chan *httptest.ResponseRecorder)
	go func() {
		postDone <- serve(nodeA, http.MethodPost, lockIDParam+"=a", bytes.NewReader([]byte(`{"serial":1}`)))
	}()
	<-objects.entered

	wantStatus(t, serve(nodeB, methodUnlock, "", bytes.NewReader(lockBody(t, LockInfo{ID: "a"}))), http.StatusOK, "UNLOCK of the stale lock")
	wantStatus(t, serve(nodeB, methodLock, "", bytes.NewReader(lockBody(t, LockInfo{ID: "b"}))), http.StatusOK, "LOCK by the new holder")
	close(objects.release)

	wantStatus(t, <-postDone, http.StatusServiceUnavailable, "POST whose guard was lost during its write")
	if len(mem.puts) != 0 {
		t.Fatalf("the POST whose guard was lost committed the state")
	}
}

// stallingLockStore answers PutIfAbsent only when its context ends, as a
// store that stops answering would.
type stallingLockStore struct {
	*memLockStore
}

func (s *stallingLockStore) PutIfAbsent(ctx context.Context, _ string, _ []byte) (bool, error) {
	<-ctx.Done()
	return false, ctx.Err()
}

// TestLock_GuardWaitHasOneDeadline: taking the guard ends at its wait limit,
// counted from the start, even when the store stops answering; the request
// answers 503 and takes no lock.
func TestLock_GuardWaitHasOneDeadline(t *testing.T) {
	locks := &stallingLockStore{memLockStore: newMemLockStore()}
	h := newNodeHandler(t, newMemObjects(), locks)
	h.locks.wait = 50 * time.Millisecond
	h.locks.poll = time.Millisecond

	done := make(chan *httptest.ResponseRecorder, 1)
	start := time.Now()
	go func() { done <- serve(h, methodLock, "", bytes.NewReader(lockBody(t, LockInfo{ID: "a"}))) }()
	select {
	case rec := <-done:
		wantStatus(t, rec, http.StatusServiceUnavailable, "LOCK on a store that does not answer")
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("taking the guard took %v, past its limit", elapsed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("taking the guard ran past its limit")
	}
}

// hangingReleaseStore answers CompareAndDelete only when its context ends,
// as a store that stops answering during a guard's release would.
type hangingReleaseStore struct {
	*memLockStore
	deadline chan bool
}

func (s *hangingReleaseStore) CompareAndDelete(ctx context.Context, _ string, _ []byte) (bool, error) {
	_, has := ctx.Deadline()
	s.deadline <- has
	<-ctx.Done()
	return false, ctx.Err()
}

// TestLock_GuardReleaseIsBounded: when the store stops answering while a
// guard is released, the request still ends within the release limit, its
// mutation stands, and the unreleased guard is left to expire (#3759).
func TestLock_GuardReleaseIsBounded(t *testing.T) {
	locks := &hangingReleaseStore{memLockStore: newMemLockStore(), deadline: make(chan bool, 1)}
	objects := newMemObjects()
	h := newNodeHandler(t, objects, locks)
	h.locks.releaseLimit = 50 * time.Millisecond

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- serve(h, http.MethodPost, "", bytes.NewReader([]byte(`{"serial":1}`))) }()
	select {
	case rec := <-done:
		wantStatus(t, rec, http.StatusOK, "POST whose guard release hangs")
	case <-time.After(5 * time.Second):
		t.Fatal("the handler stayed blocked in the guard's release")
	}
	if !<-locks.deadline {
		t.Fatal("the guard's release ran without a deadline")
	}
	if len(objects.puts) != 1 {
		t.Fatalf("the POST committed %d writes, want 1", len(objects.puts))
	}
	raw, err := locks.Get(context.Background(), guardKey("t1", "prod"))
	if err != nil {
		t.Fatalf("the unreleased guard is gone: %v", err)
	}
	var g guardRecord
	if err := json.Unmarshal(raw, &g); err != nil || g.Expires <= time.Now().UnixNano() {
		t.Fatalf("the unreleased guard does not expire later: %s", raw)
	}
}
