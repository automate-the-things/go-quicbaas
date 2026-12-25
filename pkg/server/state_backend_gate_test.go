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

package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// gatedRequest serves one request through g on its own goroutine, to a
// handler that runs until its context ends or finish is closed. It returns
// once the handler runs; the channel answers whether the context ended.
func gatedRequest(g *stateBackendGate, finish <-chan struct{}) <-chan bool {
	entered := make(chan struct{})
	canceled := make(chan bool, 1)
	h := g.wrap(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-r.Context().Done():
			canceled <- true
		case <-finish:
			canceled <- false
		}
	}))
	go h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	<-entered
	return canceled
}

// TestStateBackendGate_CloseCancelsInFlight proves close cancels a request
// that does not finish within the grace, and returns after it left.
func TestStateBackendGate_CloseCancelsInFlight(t *testing.T) {
	var g stateBackendGate
	canceled := gatedRequest(&g, nil)
	require.True(t, g.close(time.Millisecond, time.Minute))
	require.True(t, <-canceled)
	require.True(t, g.close(0, time.Minute), "a second close")
}

// TestStateBackendGate_CloseLetsInFlightFinish proves a request that
// finishes within the grace is not canceled, while a new one is refused.
func TestStateBackendGate_CloseLetsInFlightFinish(t *testing.T) {
	var g stateBackendGate
	finish := make(chan struct{})
	canceled := gatedRequest(&g, finish)
	closed := make(chan bool, 1)
	go func() { closed <- g.close(time.Minute, time.Minute) }()

	refused := g.wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	require.Eventually(t, func() bool {
		rec := httptest.NewRecorder()
		refused.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		return rec.Code == http.StatusServiceUnavailable
	}, 10*time.Second, time.Millisecond)

	close(finish)
	require.True(t, <-closed)
	require.False(t, <-canceled)
}

// TestStateBackendGate_CloseIsBounded proves close gives up on a request
// that ignores its cancellation, and reports it.
func TestStateBackendGate_CloseIsBounded(t *testing.T) {
	var g stateBackendGate
	entered, release, left := make(chan struct{}), make(chan struct{}), make(chan struct{})
	h := g.wrap(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(entered)
		<-release
	}))
	go func() {
		defer close(left)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}()
	<-entered
	require.False(t, g.close(time.Millisecond, time.Millisecond))
	close(release)
	<-left
}
