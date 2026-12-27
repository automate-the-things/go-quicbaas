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
	"context"
	"net/http"
	"sync"
	"time"
)

const (
	// stateGateGrace is how long close lets the state requests in flight
	// finish by themselves.
	stateGateGrace = 5 * time.Second
	// stateGateLimit is how long close then waits for the requests it
	// canceled. It is longer than the state backend takes at most to release
	// its write guard after a cancellation (5 s).
	stateGateLimit = 10 * time.Second
)

// stateBackendGate admits requests to the state backend while the node's
// catalog runs. The REST listeners outlive the catalog manager on shutdown,
// and the state backend keeps its locks in the catalog's KV: without the
// gate, a LOCK arriving in between would be granted by a stopping node. The
// zero value admits requests; a closed gate stays closed, as a Server is
// shut down once.
type stateBackendGate struct {
	mu     sync.Mutex
	closed bool
	// cancels holds the cancel function of each request in flight.
	cancels map[*http.Request]context.CancelFunc
	// idle is made by close and closed when the last request leaves.
	idle chan struct{}
}

// wrap returns next behind the gate: a request that arrives after close is
// answered 503 and does not reach next.
func (g *stateBackendGate) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		if !g.enter(r, cancel) {
			http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
			return
		}
		defer g.leave(r)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (g *stateBackendGate) enter(r *http.Request, cancel context.CancelFunc) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return false
	}
	if g.cancels == nil {
		g.cancels = make(map[*http.Request]context.CancelFunc)
	}
	g.cancels[r] = cancel
	return true
}

func (g *stateBackendGate) leave(r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.cancels, r)
	if g.closed && len(g.cancels) == 0 {
		close(g.idle)
	}
}

// close refuses every later request and waits for those in flight: up to
// grace for them to finish, then it cancels them and waits up to limit more.
// It reports whether none is left. One that is left holds a canceled
// context, with which the state backend takes no lock.
func (g *stateBackendGate) close(grace, limit time.Duration) bool {
	g.mu.Lock()
	if !g.closed {
		g.closed = true
		g.idle = make(chan struct{})
		if len(g.cancels) == 0 {
			close(g.idle)
		}
	}
	idle := g.idle
	g.mu.Unlock()

	if waitClosed(idle, grace) {
		return true
	}
	g.mu.Lock()
	for _, cancel := range g.cancels {
		cancel()
	}
	g.mu.Unlock()
	return waitClosed(idle, limit)
}

// waitClosed waits up to d for ch to be closed and reports whether it was.
func waitClosed(ch <-chan struct{}, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ch:
		return true
	case <-timer.C:
		return false
	}
}
