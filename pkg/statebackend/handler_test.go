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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// memObjects is the put, get and delete of service.ObjectStorageService over
// a map keyed by tenant and key; the other verbs are not used.
type memObjects struct {
	service.ObjectStorageService
	mu   sync.Mutex
	data map[string][]byte
	puts []*service.PutObjectRequest
}

func newMemObjects() *memObjects {
	return &memObjects{data: map[string][]byte{}}
}

func (m *memObjects) PutObject(ctx context.Context, req *service.PutObjectRequest) (*service.PutObjectResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// The commit check runs at commit time, as the object service runs it.
	if err := objectscope.CommitCheck(ctx); err != nil {
		return nil, err
	}
	m.data[req.TenantID+"|"+req.Key] = append([]byte(nil), req.Value...)
	m.puts = append(m.puts, req)
	return &service.PutObjectResponse{}, nil
}

func (m *memObjects) GetObject(_ context.Context, req *service.GetObjectRequest) (*service.GetObjectResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[req.TenantID+"|"+req.Key]
	if !ok {
		return nil, service.ErrNotFound
	}
	return &service.GetObjectResponse{Key: req.Key, Value: append([]byte(nil), v...)}, nil
}

func (m *memObjects) DeleteObject(ctx context.Context, req *service.DeleteObjectRequest) (*service.DeleteObjectResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := req.TenantID + "|" + req.Key
	if _, ok := m.data[k]; !ok {
		return nil, service.ErrNotFound
	}
	if err := objectscope.CommitCheck(ctx); err != nil {
		return nil, err
	}
	delete(m.data, k)
	return &service.DeleteObjectResponse{}, nil
}

const tenantHeader = "X-Test-Tenant"

// nameHeader carries the state name in tests, as the {name} path parameter
// does behind the route.
const nameHeader = "X-Test-State"

func headerTenant(r *http.Request) (string, error) {
	return r.Header.Get(tenantHeader), nil
}

func headerName(r *http.Request) string {
	return r.Header.Get(nameHeader)
}

type fixture struct {
	h       http.Handler
	objects *memObjects
	locks   *memLockStore
}

func newFixture(t *testing.T, maxState int64) *fixture {
	t.Helper()
	f := &fixture{objects: newMemObjects(), locks: newMemLockStore()}
	h, err := newHandler(Config{Objects: f.objects, Tenant: headerTenant, Name: headerName, MaxStateBytes: maxState}, f.locks)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	f.h = h
	return f
}

func (f *fixture) do(t *testing.T, tenant, method, name, query string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	target := "/api/v1/state/" + url.PathEscape(name)
	if query != "" {
		target += "?" + query
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rd)
	if tenant != "" {
		req.Header.Set(tenantHeader, tenant)
	}
	rec := httptest.NewRecorder()
	req.Header.Set(nameHeader, name)
	f.h.ServeHTTP(rec, req)
	return rec
}

func lockBody(t *testing.T, info LockInfo) []byte {
	t.Helper()
	b, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func wantStatus(t *testing.T, rec *httptest.ResponseRecorder, want int, what string) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("%s: status %d, want %d (body %q)", what, rec.Code, want, rec.Body.String())
	}
}

func wantHolder(t *testing.T, rec *httptest.ResponseRecorder, id string) {
	t.Helper()
	wantStatus(t, rec, http.StatusLocked, "locked")
	var got LockInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("423 body %q is not lock info: %v", rec.Body.String(), err)
	}
	if got.ID != id {
		t.Fatalf("423 names holder %q, want %q", got.ID, id)
	}
}

func TestHandler_GetPostDelete(t *testing.T) {
	f := newFixture(t, 0)
	state := []byte(`{"version":4,"serial":1,"lineage":"x","resources":[]}`)

	wantStatus(t, f.do(t, "t1", http.MethodGet, "prod", "", nil), http.StatusNotFound, "GET absent")
	wantStatus(t, f.do(t, "t1", http.MethodPost, "prod", "", state), http.StatusOK, "POST")

	rec := f.do(t, "t1", http.MethodGet, "prod", "", nil)
	wantStatus(t, rec, http.StatusOK, "GET")
	if !bytes.Equal(rec.Body.Bytes(), state) {
		t.Fatalf("GET body %q, want %q", rec.Body.Bytes(), state)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("GET content type %q", ct)
	}

	put := f.objects.puts[0]
	if put.Key != stateNamespace+":prod" || put.TenantID != "t1" {
		t.Fatalf("PutObject key %q tenant %q, want %q t1", put.Key, put.TenantID, stateNamespace+":prod")
	}

	wantStatus(t, f.do(t, "t2", http.MethodGet, "prod", "", nil), http.StatusNotFound, "GET as other tenant")

	wantStatus(t, f.do(t, "t1", http.MethodDelete, "prod", "", nil), http.StatusOK, "DELETE")
	wantStatus(t, f.do(t, "t1", http.MethodGet, "prod", "", nil), http.StatusNotFound, "GET after DELETE")
	wantStatus(t, f.do(t, "t1", http.MethodDelete, "prod", "", nil), http.StatusOK, "DELETE absent")
}

func TestHandler_PostUnderOwnLock(t *testing.T) {
	f := newFixture(t, 0)
	wantStatus(t, f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "a"})), http.StatusOK, "LOCK")
	wantStatus(t, f.do(t, "t1", http.MethodPost, "prod", "ID=a", []byte(`{}`)), http.StatusOK, "POST with own lock")
	wantStatus(t, f.do(t, "t1", methodUnlock, "prod", "", lockBody(t, LockInfo{ID: "a"})), http.StatusOK, "UNLOCK")
	wantStatus(t, f.do(t, "t1", http.MethodPost, "prod", "ID=a", []byte(`{}`)), http.StatusConflict, "POST with released lock")
	wantStatus(t, f.do(t, "t1", http.MethodPost, "prod", "", []byte(`{}`)), http.StatusOK, "POST unlocked without id")
}

func TestHandler_LockHeldAnswers423WithHolder(t *testing.T) {
	f := newFixture(t, 0)
	holder := LockInfo{ID: "a", Operation: "OperationTypeApply", Who: "alice@host", Version: "1.9.0", Created: "2026-01-01T00:00:00Z", Path: "prod"}
	wantStatus(t, f.do(t, "t1", methodLock, "prod", "", lockBody(t, holder)), http.StatusOK, "first LOCK")

	rec := f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "b", Who: "bob"}))
	wantHolder(t, rec, "a")
	var got LockInfo
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got != holder {
		t.Fatalf("423 holder %+v, want %+v", got, holder)
	}

	// Another tenant's state of the same name is a different lock.
	wantStatus(t, f.do(t, "t2", methodLock, "prod", "", lockBody(t, LockInfo{ID: "c"})), http.StatusOK, "LOCK as other tenant")

	wantHolder(t, f.do(t, "t1", methodUnlock, "prod", "", lockBody(t, LockInfo{ID: "b"})), "a")
	wantHolder(t, f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "b"})), "a")
	wantStatus(t, f.do(t, "t1", methodUnlock, "prod", "", lockBody(t, LockInfo{ID: "a"})), http.StatusOK, "UNLOCK by the holder")
	wantStatus(t, f.do(t, "t1", methodUnlock, "prod", "", lockBody(t, LockInfo{ID: "a"})), http.StatusConflict, "UNLOCK of no lock")
	wantStatus(t, f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "b"})), http.StatusOK, "LOCK after release")
}

// TestHandler_EmptyUnlockReleasesTheHeldLock: an UNLOCK with an empty body,
// which tofu force-unlock sends, frees the lock whoever took it, and the
// apply that lost it writes nothing more.
func TestHandler_EmptyUnlockReleasesTheHeldLock(t *testing.T) {
	f := newFixture(t, 0)
	wantStatus(t, f.do(t, "t1", methodUnlock, "prod", "", nil), http.StatusConflict, "empty UNLOCK of no lock")
	wantStatus(t, f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "a"})), http.StatusOK, "LOCK")
	wantStatus(t, f.do(t, "t1", http.MethodPost, "prod", "ID=a", []byte(`{"serial":1}`)), http.StatusOK, "POST by the holder")

	wantStatus(t, f.do(t, "t1", methodUnlock, "prod", "", nil), http.StatusOK, "empty UNLOCK")
	wantStatus(t, f.do(t, "t1", http.MethodPost, "prod", "ID=a", []byte(`{"serial":2}`)), http.StatusConflict, "POST under the released lock")
	wantStatus(t, f.do(t, "t1", http.MethodDelete, "prod", "ID=a", nil), http.StatusConflict, "DELETE under the released lock")

	wantStatus(t, f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "b"})), http.StatusOK, "LOCK after the release")
	wantHolder(t, f.do(t, "t1", http.MethodPost, "prod", "ID=a", []byte(`{"serial":2}`)), "b")
	if got := f.do(t, "t1", http.MethodGet, "prod", "", nil).Body.String(); got != `{"serial":1}` {
		t.Fatalf("the apply that lost its lock changed the state to %q", got)
	}
}

// TestHandler_UnlockBodyWithoutIDIsRefused: only an empty body forces the
// release; one that is not empty and names no lock is refused and the lock
// stays held.
func TestHandler_UnlockBodyWithoutIDIsRefused(t *testing.T) {
	f := newFixture(t, 0)
	wantStatus(t, f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "a"})), http.StatusOK, "LOCK")
	for _, body := range []string{`{}`, `{"ID":""}`, `{"Who":"x"}`, `null`, ` `, `nope`} {
		wantStatus(t, f.do(t, "t1", methodUnlock, "prod", "", []byte(body)), http.StatusBadRequest, "UNLOCK with body "+body)
		wantHolder(t, f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "b"})), "a")
	}
}

// TestHandler_EmptyUnlockOfAnotherTenantLeavesTheLock: an empty UNLOCK
// reaches only the caller's own tenant's lock.
func TestHandler_EmptyUnlockOfAnotherTenantLeavesTheLock(t *testing.T) {
	f := newFixture(t, 0)
	wantStatus(t, f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "a"})), http.StatusOK, "LOCK")
	wantStatus(t, f.do(t, "t2", methodUnlock, "prod", "", nil), http.StatusConflict, "empty UNLOCK as another tenant")
	wantStatus(t, f.do(t, "", methodUnlock, "prod", "", nil), http.StatusForbidden, "empty UNLOCK without a tenant")
	wantHolder(t, f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "b"})), "a")
}

func TestHandler_PostAndDeleteUnderAnotherLock423(t *testing.T) {
	f := newFixture(t, 0)
	wantStatus(t, f.do(t, "t1", http.MethodPost, "prod", "", []byte(`{"serial":1}`)), http.StatusOK, "seed POST")
	wantStatus(t, f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "a"})), http.StatusOK, "LOCK")

	wantHolder(t, f.do(t, "t1", http.MethodPost, "prod", "ID=b", []byte(`{"serial":2}`)), "a")
	wantHolder(t, f.do(t, "t1", http.MethodPost, "prod", "", []byte(`{"serial":2}`)), "a")
	wantHolder(t, f.do(t, "t1", http.MethodDelete, "prod", "", nil), "a")
	wantHolder(t, f.do(t, "t1", http.MethodDelete, "prod", "ID=b", nil), "a")

	rec := f.do(t, "t1", http.MethodGet, "prod", "", nil)
	wantStatus(t, rec, http.StatusOK, "GET")
	if rec.Body.String() != `{"serial":1}` {
		t.Fatalf("state changed under another lock: %q", rec.Body.String())
	}
	wantStatus(t, f.do(t, "t1", http.MethodDelete, "prod", "ID=a", nil), http.StatusOK, "DELETE with own lock")
}

func TestHandler_RefusesBadRequests(t *testing.T) {
	f := newFixture(t, 8)
	for _, name := range []string{"", "..", ".hidden", "a/b", "a b", strings.Repeat("x", 129)} {
		wantStatus(t, f.do(t, "t1", http.MethodGet, name, "", nil), http.StatusBadRequest, "name "+name)
	}
	wantStatus(t, f.do(t, "", http.MethodGet, "prod", "", nil), http.StatusForbidden, "no tenant")
	wantStatus(t, f.do(t, "t1", http.MethodPut, "prod", "", nil), http.StatusMethodNotAllowed, "PUT")
	wantStatus(t, f.do(t, "t1", http.MethodPost, "prod", "", []byte("123456789")), http.StatusRequestEntityTooLarge, "oversized state")
	wantStatus(t, f.do(t, "t1", methodLock, "prod", "", []byte(`{"Who":"x"}`)), http.StatusBadRequest, "LOCK without ID")
	wantStatus(t, f.do(t, "t1", methodLock, "prod", "", nil), http.StatusBadRequest, "LOCK without body")
	wantStatus(t, f.do(t, "t1", methodUnlock, "prod", "", []byte(`nope`)), http.StatusBadRequest, "UNLOCK bad body")
}

// TestHandler_ServerBodyLimitAnswers413 proves a state the server's own
// body limit cuts off, below the backend's limit, answers 413 and stores
// nothing.
func TestHandler_ServerBodyLimitAnswers413(t *testing.T) {
	f := newFixture(t, 1<<20)
	inner := f.h
	f.h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 8)
		inner.ServeHTTP(w, r)
	})
	wantStatus(t, f.do(t, "t1", http.MethodPost, "prod", "", []byte("123456789")), http.StatusRequestEntityTooLarge, "state above the server's limit")
	wantStatus(t, f.do(t, "t1", http.MethodGet, "prod", "", nil), http.StatusNotFound, "GET after the refused POST")
	wantStatus(t, f.do(t, "t1", http.MethodPost, "prod", "", []byte("12345678")), http.StatusOK, "state at the server's limit")
}

func TestHandler_TenantErrorRefused(t *testing.T) {
	h, err := newHandler(Config{Objects: newMemObjects(), Tenant: func(*http.Request) (string, error) {
		return "t1", errors.New("no identity")
	}, Name: func(*http.Request) string { return "prod" }}, newMemLockStore())
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	wantStatus(t, rec, http.StatusForbidden, "tenant error")
}

func TestHandler_StoreErrorsAreInternal(t *testing.T) {
	f := newFixture(t, 0)
	f.locks.err = errors.New("store down: secret detail")
	rec := f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "a"}))
	wantStatus(t, rec, http.StatusInternalServerError, "LOCK on failing store")
	if strings.Contains(rec.Body.String(), "secret detail") {
		t.Fatalf("error body leaks the store error: %q", rec.Body.String())
	}
}

// logLine is one line a recordingLogger received.
type logLine struct {
	level string
	msg   string
	args  []any
}

// recordingLogger records the lines logged through it.
type recordingLogger struct {
	mu    sync.Mutex
	lines []logLine
}

func (l *recordingLogger) add(level, msg string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, logLine{level: level, msg: msg, args: args})
}

func (l *recordingLogger) recorded() []logLine {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]logLine(nil), l.lines...)
}

func (l *recordingLogger) Debug(msg string, args ...any) { l.add("debug", msg, args...) }
func (l *recordingLogger) Debugf(format string, args ...interface{}) {
	l.add("debug", fmt.Sprintf(format, args...))
}
func (l *recordingLogger) Info(msg string, args ...any) { l.add("info", msg, args...) }
func (l *recordingLogger) Infof(format string, args ...interface{}) {
	l.add("info", fmt.Sprintf(format, args...))
}
func (l *recordingLogger) Warn(msg string, args ...any) { l.add("warn", msg, args...) }
func (l *recordingLogger) Warnf(format string, args ...interface{}) {
	l.add("warn", fmt.Sprintf(format, args...))
}
func (l *recordingLogger) Error(msg string, args ...any) { l.add("error", msg, args...) }
func (l *recordingLogger) Errorf(format string, args ...interface{}) {
	l.add("error", fmt.Sprintf(format, args...))
}
func (l *recordingLogger) Fatal(msg string) { l.add("fatal", msg) }
func (l *recordingLogger) Fatalf(format string, args ...interface{}) {
	l.add("fatal", fmt.Sprintf(format, args...))
}
func (l *recordingLogger) WithField(string, interface{}) interfaces.Logger     { return l }
func (l *recordingLogger) WithFields(map[string]interface{}) interfaces.Logger { return l }
func (l *recordingLogger) WithError(error) interfaces.Logger                   { return l }

// field returns the value logged under key in line, and whether it is there.
func (line logLine) field(key string) (any, bool) {
	for i := 0; i+1 < len(line.args); i += 2 {
		if k, ok := line.args[i].(string); ok && k == key {
			return line.args[i+1], true
		}
	}
	return nil, false
}

// TestHandler_ServerErrorIsLoggedWithCause proves a GET that fails in the
// object store is logged once at error level with its method, state,
// tenant, status and underlying error, while the client gets only the
// status text.
func TestHandler_ServerErrorIsLoggedWithCause(t *testing.T) {
	log := &recordingLogger{}
	objects := &lookupFailObjects{memObjects: newMemObjects(), err: errors.New("catalog lookup: kv detail")}
	h, err := newHandler(Config{Objects: objects, Tenant: headerTenant, Name: headerName, Logger: log}, newMemLockStore())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{h: h}
	rec := f.do(t, "t1", http.MethodGet, "prod", "", nil)
	wantStatus(t, rec, http.StatusInternalServerError, "GET on a failing object store")
	if strings.Contains(rec.Body.String(), "kv detail") {
		t.Fatalf("error body leaks the store error: %q", rec.Body.String())
	}
	lines := log.recorded()
	if len(lines) != 1 || lines[0].level != "error" {
		t.Fatalf("logged %+v, want one error line", lines)
	}
	want := map[string]any{"method": http.MethodGet, "state": "prod", "tenant": "t1", "status": http.StatusInternalServerError}
	for key, value := range want {
		if got, ok := lines[0].field(key); !ok || got != value {
			t.Errorf("logged %s = %v, want %v", key, got, value)
		}
	}
	if got, _ := lines[0].field("error"); !strings.Contains(fmt.Sprint(got), "catalog lookup: kv detail") {
		t.Errorf("logged error = %v, want the underlying error", got)
	}
}

// TestHandler_ClientErrorsAreNotLogged proves a missing state (404) and a
// held lock (423) are answered without a log line.
func TestHandler_ClientErrorsAreNotLogged(t *testing.T) {
	log := &recordingLogger{}
	h, err := newHandler(Config{Objects: newMemObjects(), Tenant: headerTenant, Name: headerName, Logger: log}, newMemLockStore())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{h: h}
	wantStatus(t, f.do(t, "t1", http.MethodGet, "prod", "", nil), http.StatusNotFound, "GET of a missing state")
	wantStatus(t, f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "a"})), http.StatusOK, "LOCK")
	wantStatus(t, f.do(t, "t1", methodLock, "prod", "", lockBody(t, LockInfo{ID: "b"})), http.StatusLocked, "LOCK held")
	if lines := log.recorded(); len(lines) != 0 {
		t.Fatalf("logged %+v, want nothing", lines)
	}
}

// lookupFailObjects fails GET and DELETE as the object-storage service does
// when its catalog lookup fails for a reason other than a miss.
type lookupFailObjects struct {
	*memObjects
	err error
}

func (o *lookupFailObjects) GetObject(context.Context, *service.GetObjectRequest) (*service.GetObjectResponse, error) {
	return nil, o.err
}

func (o *lookupFailObjects) DeleteObject(context.Context, *service.DeleteObjectRequest) (*service.DeleteObjectResponse, error) {
	return nil, o.err
}

// TestHandler_CatalogLookupFailureIsNotAbsence: a failed lookup is a server
// error, never "no state" on GET or "deleted" on DELETE (#3728).
func TestHandler_CatalogLookupFailureIsNotAbsence(t *testing.T) {
	objects := &lookupFailObjects{memObjects: newMemObjects(), err: fmt.Errorf("objectstorage: read catalog entry: %w", errors.New("catalog unavailable"))}
	h, err := newHandler(Config{Objects: objects, Tenant: headerTenant, Name: headerName}, newMemLockStore())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{h: h, objects: objects.memObjects}
	wantStatus(t, f.do(t, "t1", http.MethodGet, "prod", "", nil), http.StatusInternalServerError, "GET on failed lookup")
	wantStatus(t, f.do(t, "t1", http.MethodDelete, "prod", "", nil), http.StatusInternalServerError, "DELETE on failed lookup")
}

// scopeCheckObjects fails a write that does not carry the state backend's
// scope, as the object-storage service refuses one under the state keyspace.
type scopeCheckObjects struct {
	*memObjects
}

func (o *scopeCheckObjects) PutObject(ctx context.Context, req *service.PutObjectRequest) (*service.PutObjectResponse, error) {
	if !objectscope.IsStateScope(ctx) {
		return nil, service.ErrForbidden
	}
	return o.memObjects.PutObject(ctx, req)
}

func (o *scopeCheckObjects) DeleteObject(ctx context.Context, req *service.DeleteObjectRequest) (*service.DeleteObjectResponse, error) {
	if !objectscope.IsStateScope(ctx) {
		return nil, service.ErrForbidden
	}
	return o.memObjects.DeleteObject(ctx, req)
}

// TestHandler_StateInReservedKeyspace: states live in the reserved keyspace
// and are written under the state backend's scope; an ordinary object named
// like a state is neither read as one nor overwritten (#3728).
func TestHandler_StateInReservedKeyspace(t *testing.T) {
	objects := &scopeCheckObjects{memObjects: newMemObjects()}
	h, err := newHandler(Config{Objects: objects, Tenant: headerTenant, Name: headerName}, newMemLockStore())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{h: h, objects: objects.memObjects}
	objects.data["t1|tfstate:prod"] = []byte("ordinary object")

	if !objectscope.IsStateKey(objectKey("prod")) {
		t.Fatalf("state key %q is outside the reserved keyspace", objectKey("prod"))
	}
	wantStatus(t, f.do(t, "t1", http.MethodGet, "prod", "", nil), http.StatusNotFound, "GET with only an ordinary object")
	wantStatus(t, f.do(t, "t1", http.MethodPost, "prod", "", []byte(`{}`)), http.StatusOK, "POST")
	wantStatus(t, f.do(t, "t1", http.MethodDelete, "prod", "", nil), http.StatusOK, "DELETE")
	if got := string(objects.data["t1|tfstate:prod"]); got != "ordinary object" {
		t.Fatalf("the ordinary object became %q", got)
	}
}

func TestHandler_NewHandlerNeedsEachDependency(t *testing.T) {
	objs, kv := newMemObjects(), catalog.NewMemoryKV()
	for name, cfg := range map[string]Config{
		"objects":    {CatalogKV: kv, Tenant: headerTenant, Name: headerName},
		"catalog KV": {Objects: objs, Tenant: headerTenant, Name: headerName},
		"tenant":     {Objects: objs, CatalogKV: kv, Name: headerName},
		"name":       {Objects: objs, CatalogKV: kv, Tenant: headerTenant},
	} {
		if _, err := NewHandler(cfg); err == nil {
			t.Errorf("NewHandler without %s: no error", name)
		}
	}
	if _, err := newHandler(Config{Objects: objs, Tenant: headerTenant, Name: headerName}, nil); err == nil {
		t.Error("newHandler without a lock store: no error")
	}
}

// TestHandler_NewHandlerKeepsLocksInTheCatalogKV: the handler NewHandler
// builds keeps its lock records in the catalog KV it is given, where a
// state write's catalog transaction can check its write guard (#3734).
func TestHandler_NewHandlerKeepsLocksInTheCatalogKV(t *testing.T) {
	kv := catalog.NewMemoryKV()
	h, err := NewHandler(Config{Objects: newMemObjects(), CatalogKV: kv, Tenant: headerTenant, Name: headerName})
	if err != nil {
		t.Fatal(err)
	}
	rec := serve(h, methodLock, "", strings.NewReader(`{"ID":"a"}`))
	wantStatus(t, rec, http.StatusOK, "LOCK")
	raw, err := kv.Get(context.Background(), []byte(lockKey("t1", "prod")))
	if err != nil {
		t.Fatalf("the lock record is not in the catalog KV: %v", err)
	}
	if info, err := parseLockInfo(raw); err != nil || info.ID != "a" {
		t.Fatalf("lock record = %q, %v; want lock a", raw, err)
	}
}
