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
	"testing"

	"github.com/go-chi/chi/v5"
	qrdbserver "github.com/jeremyhahn/go-qrdb/sdk/go/server"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/sealedwindow"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// reachedHandler records whether a request reached next, the real go-qrdb
// sealed-window handler.
type reachedHandler struct {
	next    http.Handler
	reached bool
}

func (h *reachedHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.reached = true
	h.next.ServeHTTP(w, r)
}

// newRealSealedWindowRESTServer is a sealed REST server whose sealed-window
// handler is go-qrdb's real one, as the sealed listener installs it.
func newRealSealedWindowRESTServer(t *testing.T) (*Server, *reachedHandler) {
	t.Helper()
	probe := &restSealedProbe{sealed: true}
	s, mockSvc := newTestServer(t)
	mockSvc.On("Health", mock.Anything, mock.Anything).Return(&service.HealthResponse{
		Status: service.HealthStatusHealthy,
		NodeID: 1,
	}, nil).Maybe()
	s.SetBarrierService(&fakeBarrierService{statusFn: func(context.Context) (*qrdbtransport.BarrierStatusResponse, error) {
		return &qrdbtransport.BarrierStatusResponse{Sealed: true, Strategy: "shamir"}, nil
	}})
	s.SetSealedWindowGate(probe, &restCeremonyStateProbe{}, sealedwindow.RESTAllowlist())
	h := &reachedHandler{next: qrdbserver.NewSealedWindowHandler(nil, nil, nil, qrdbserver.NewSealedWindowListenerProbe(probe, nil))}
	s.SetSealedWindowHandler(h)
	return s, h
}

// sealedWindowRouteProbe turns one REST allowlist entry ("METHOD /path",
// "/path" or the "/prefix/" form) into the methods and a concrete path to
// route-match it with.
func sealedWindowRouteProbe(entry string) ([]string, string) {
	methods := []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete}
	path := entry
	if method, rest, ok := strings.Cut(entry, " "); ok {
		methods = []string{method}
		path = rest
	}
	if strings.HasSuffix(path, "/") {
		path += "probe"
	}
	return methods, path
}

// TestRESTSealedWindow_EveryAllowlistedRouteIsMounted pins that the sealed
// REST listener serves every route its own sealed allowlist names: an
// allowlisted path the native router does not carry is mounted on the
// sealed-window handler instead of falling through to 404.
func TestRESTSealedWindow_EveryAllowlistedRouteIsMounted(t *testing.T) {
	s, h := newRealSealedWindowRESTServer(t)

	for _, entry := range sealedwindow.RESTAllowlist() {
		methods, path := sealedWindowRouteProbe(entry)
		mounted := false
		for _, method := range methods {
			if s.router.Match(chi.NewRouteContext(), method, path) {
				mounted = true
				break
			}
		}
		assert.True(t, mounted, "allowlisted sealed REST route %q is not mounted", entry)
	}

	// Maintainer decision 2026-12-11: go-quicbaas conforms to go-qrdb
	// v0.58.7, whose REST sealed-window gate refuses officer registration
	// on this (already initialized) fixture, the verb being pre-operational
	// only, and seals barrier status. Both stay mounted (asserted above) but
	// are answered with the sealed envelope before any handler runs.
	for _, probe := range []struct{ method, path string }{
		{http.MethodPost, "/v1/barrier/officers"},
		{http.MethodGet, "/v1/barrier/status"},
	} {
		h.reached = false
		req := httptest.NewRequest(probe.method, probe.path, nil)
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, req)
		assert.False(t, h.reached, "%s %s reached the sealed-window handler", probe.method, probe.path)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "%s %s body %q", probe.method, probe.path, rec.Body.String())
	}
}

// TestRESTSealedWindow_HealthAndStatusAliasesRefusedWhileSealed: the sealed
// listener refuses the health and status aliases with the sealed envelope,
// per the maintainer decision 2026-12-11 (go-qrdb v0.58.7 seals Health and
// Status, and go-quicbaas conforms).
func TestRESTSealedWindow_HealthAndStatusAliasesRefusedWhileSealed(t *testing.T) {
	s, h := newRealSealedWindowRESTServer(t)
	serve := func(method, path string) *httptest.ResponseRecorder {
		h.reached = false
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}

	// Maintainer decision 2026-12-11: go-quicbaas conforms to go-qrdb
	// v0.58.7, whose sealed-window table seals Health and Status. Every alias
	// (and the barrier status it mirrors) answers the sealed envelope, and
	// the gate refuses before method routing, so POST /health is refused too.
	for _, probe := range []struct{ method, path string }{
		{http.MethodGet, "/health"},
		{http.MethodGet, "/v1/health"},
		{http.MethodGet, "/status"},
		{http.MethodGet, "/v1/barrier/status"},
		{http.MethodPost, "/health"},
	} {
		t.Run(probe.method+" "+probe.path, func(t *testing.T) {
			rec := serve(probe.method, probe.path)
			require.Equal(t, http.StatusServiceUnavailable, rec.Code, "body %q", rec.Body.String())
			assert.JSONEq(t, `{"error":"barrier sealed","code":"SEALED"}`, rec.Body.String())
			assert.False(t, h.reached, "%s %s reached the sealed-window handler", probe.method, probe.path)
		})
	}
}
