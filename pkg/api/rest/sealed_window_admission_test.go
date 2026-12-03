//go:build rest

// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsealedwindow "github.com/jeremyhahn/go-qrdb/pkg/api/sealedwindow"
)

// recordingListener is a sealedListenerProbe that records every Admit.
type recordingListener struct {
	sealed atomic.Bool
	mu     sync.Mutex
	admits []bool
}

func (l *recordingListener) IsSealed() bool                      { return l.sealed.Load() }
func (l *recordingListener) EnrollmentOpen(context.Context) bool { return true }
func (l *recordingListener) Admit(transition bool) func() {
	l.mu.Lock()
	l.admits = append(l.admits, transition)
	l.mu.Unlock()
	return func() {}
}

func (l *recordingListener) take() []bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.admits
	l.admits = nil
	return out
}

// admissionListener is a sealedListenerProbe over a real Admission.
type admissionListener struct {
	sealed    atomic.Bool
	admission *qrdbsealedwindow.Admission
}

func (l *admissionListener) IsSealed() bool                      { return l.sealed.Load() }
func (l *admissionListener) EnrollmentOpen(context.Context) bool { return true }
func (l *admissionListener) Admit(transition bool) func()        { return l.admission.Admit(transition) }

func waitBriefly() <-chan time.Time { return time.After(150 * time.Millisecond) }

func serveSealed(s *Server, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestRESTSealedWindowAdmission_NativeRoutesShareTheListenerAdmission(t *testing.T) {
	s := newSealedGateRESTServer(t, &restSealedProbe{sealed: true})
	s.SetSealedWindowHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(sealedWindowStubHeader, "1")
		w.WriteHeader(http.StatusOK)
	}))
	listener := &recordingListener{}
	listener.sealed.Store(true)
	s.SetSealedWindowAdmission(listener)

	// A native unseal holds the admission exclusively.
	rec := serveSealed(s, http.MethodPost, "/v1/barrier/unseal")
	assert.Empty(t, rec.Header().Get(sealedWindowStubHeader))
	assert.Equal(t, []bool{true}, listener.take())

	// A native non-transition route holds it shared.
	serveSealed(s, http.MethodGet, "/v1/barrier/status")
	assert.Equal(t, []bool{false}, listener.take())

	// The mounted qrdb handler admits on the same probe itself; the native
	// middleware must not admit it a second time.
	rec = serveSealed(s, http.MethodPost, "/v1/barrier/officers")
	assert.Equal(t, "1", rec.Header().Get(sealedWindowStubHeader))
	assert.Empty(t, listener.take())
}

func TestRESTSealedWindowAdmission_RefusesNativeRoutesOnceUnsealed(t *testing.T) {
	s := newSealedGateRESTServer(t, &restSealedProbe{sealed: true})
	listener := &recordingListener{}
	s.SetSealedWindowAdmission(listener) // sealed is false: another transport unsealed

	for _, path := range []string{"/v1/barrier/status", "/v1/barrier/unseal"} {
		rec := serveSealed(s, http.MethodPost, path)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, path)
		assert.Contains(t, rec.Body.String(), qrdbsealedwindow.ClosedMessage, path)
	}
}

func TestRESTSealedWindowAdmission_UnsealWaitsForRequestsInFlight(t *testing.T) {
	s := newSealedGateRESTServer(t, &restSealedProbe{sealed: true})
	var admission qrdbsealedwindow.Admission
	listener := &admissionListener{admission: &admission}
	listener.sealed.Store(true)
	s.SetSealedWindowAdmission(listener)

	// An anonymous request on another transport is in flight.
	releaseOther := admission.Admit(false)

	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- serveSealed(s, http.MethodPost, "/v1/barrier/unseal") }()
	select {
	case <-done:
		t.Fatal("native unseal ran while another transport's request was in flight")
	case <-waitBriefly():
	}
	releaseOther()
	<-done
}

// afterRecorder writes the response only after the after channel closes. The
// timeout 503 is written on the request goroutine; waiting for the handler to
// have started orders the handler goroutine's routing before the outer
// middlewares read the route context, so the race detector checks only the
// admission.
type afterRecorder struct {
	*httptest.ResponseRecorder
	after <-chan struct{}
}

func (r *afterRecorder) WriteHeader(code int) {
	<-r.after
	r.ResponseRecorder.WriteHeader(code)
}

func (r *afterRecorder) Write(b []byte) (int, error) {
	<-r.after
	return r.ResponseRecorder.Write(b)
}

// TestRESTSealedWindowAdmission_TimedOutHandlerKeepsAdmission checks that a
// request the timeout middleware gave up on keeps its admission until its
// handler returns, so an unseal cannot run beside it.
func TestRESTSealedWindowAdmission_TimedOutHandlerKeepsAdmission(t *testing.T) {
	s := newSealedGateRESTServer(t, &restSealedProbe{sealed: true})
	s.config.RequestTimeout = 50 * time.Millisecond
	finish := make(chan struct{})
	entered := make(chan struct{})
	s.SetBarrierService(&fakeBarrierService{unsealFn: func(context.Context, []byte) error {
		close(entered)
		<-finish // keeps running after the request timed out
		return nil
	}})
	var admission qrdbsealedwindow.Admission
	listener := &admissionListener{admission: &admission}
	listener.sealed.Store(true)
	s.SetSealedWindowAdmission(listener)

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := &afterRecorder{ResponseRecorder: httptest.NewRecorder(), after: entered}
		s.router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/barrier/unseal", strings.NewReader("{}")))
		done <- rec.ResponseRecorder
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(finish)
		t.Fatal("the unseal handler never ran")
	}
	var rec *httptest.ResponseRecorder
	select {
	case rec = <-done:
	case <-time.After(2 * time.Second):
		close(finish)
		t.Fatal("the request did not time out")
	}
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)

	admitted := make(chan struct{})
	go func() {
		release := admission.Admit(false)
		release()
		close(admitted)
	}()
	select {
	case <-admitted:
		close(finish)
		t.Fatal("admission was released while the timed-out unseal handler still ran")
	case <-waitBriefly():
	}
	close(finish)
	select {
	case <-admitted:
	case <-time.After(2 * time.Second):
		t.Fatal("admission was not released when the unseal handler returned")
	}
}

// TestRESTSealedWindowAdmission_TimedOutWhileWaitingNeverRoutes: a request
// that times out while it waits for admission returns without routing, and
// the admission it is granted late is released, not leaked.
func TestRESTSealedWindowAdmission_TimedOutWhileWaitingNeverRoutes(t *testing.T) {
	s := newSealedGateRESTServer(t, &restSealedProbe{sealed: true})
	s.config.RequestTimeout = 50 * time.Millisecond
	var ran atomic.Bool
	s.SetBarrierService(&fakeBarrierService{unsealFn: func(context.Context, []byte) error {
		ran.Store(true)
		return nil
	}})
	var admission qrdbsealedwindow.Admission
	listener := &admissionListener{admission: &admission}
	listener.sealed.Store(true)
	s.SetSealedWindowAdmission(listener)

	hold := admission.Admit(true) // an exclusive transition in flight
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/barrier/unseal", strings.NewReader("{}")))
		done <- rec
	}()
	var rec *httptest.ResponseRecorder
	select {
	case rec = <-done:
	case <-time.After(2 * time.Second):
		hold()
		t.Fatal("the request waiting for admission did not time out")
	}
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	hold()

	// The late admission is released: an exclusive admission is granted again.
	again := make(chan struct{})
	go func() {
		release := admission.Admit(true)
		release()
		close(again)
	}()
	select {
	case <-again:
	case <-time.After(2 * time.Second):
		t.Fatal("the timed-out request's late admission was never released")
	}
	<-waitBriefly()
	require.False(t, ran.Load(), "the handler ran after its request timed out")
}
