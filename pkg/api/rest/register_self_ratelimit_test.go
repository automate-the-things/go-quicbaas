//go:build rest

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

package rest

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
)

const registerSelfBeginPath = "/api/v1/auth/register/begin"

// serveRegisterBegin sends one self-registration begin at h from source with
// the given headers and returns the recorded response.
func serveRegisterBegin(h http.Handler, source string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, registerSelfBeginPath, nil)
	req.RemoteAddr = source
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestRateLimitSelfRegistrationBegin_RefusesBeyondLimit: one source gets
// selfRegistrationBeginRateLimit begins in a burst, and the next one in the
// same second is the limiter's typed refusal.
func TestRateLimitSelfRegistrationBegin_RefusesBeyondLimit(t *testing.T) {
	reached := 0
	h := RateLimitSelfRegistrationBegin(countingHandler(&reached))
	source := uniqueSource()

	for i := range selfRegistrationBeginRateLimit {
		if rec := serveRegisterBegin(h, source, nil); rec.Code != http.StatusOK {
			t.Fatalf("begin %d inside the allowance got %d, want 200", i+1, rec.Code)
		}
	}
	requireRateLimited(t, serveRegisterBegin(h, source, nil))
	if reached != selfRegistrationBeginRateLimit {
		t.Fatalf("%d begins reached the handler, want %d", reached, selfRegistrationBeginRateLimit)
	}

	// The bound is per source: another source still gets its allowance.
	if rec := serveRegisterBegin(h, uniqueSource(), nil); rec.Code != http.StatusOK {
		t.Fatalf("an unrelated source got %d after another was throttled; the limit is not per source", rec.Code)
	}
}

// TestRateLimitSelfRegistrationBegin_IgnoresForwardedHeaders: the limiter
// keys on the transport peer, so a fresh forged client identity on every
// request does not refill the bucket.
func TestRateLimitSelfRegistrationBegin_IgnoresForwardedHeaders(t *testing.T) {
	for _, header := range []string{"X-Forwarded-For", "X-Real-IP"} {
		t.Run(header, func(t *testing.T) {
			reached := 0
			h := RateLimitSelfRegistrationBegin(countingHandler(&reached))
			source := uniqueSource()

			const attempts = selfRegistrationBeginRateLimit * 5
			refused := 0
			for i := range attempts {
				forged := map[string]string{header: "198.51.100." + strconv.Itoa(i%256)}
				if serveRegisterBegin(h, source, forged).Code == http.StatusTooManyRequests {
					refused++
				}
			}
			if refused == 0 {
				t.Fatalf("all %d begins were admitted while rotating %s; the limiter keys on a caller-controlled header", attempts, header)
			}
			if reached > selfRegistrationBeginRateLimit+1 {
				t.Fatalf("%d begins reached the handler while rotating %s, want at most ~%d",
					reached, header, selfRegistrationBeginRateLimit+1)
			}
		})
	}
}

// TestRateLimitSelfRegistrationBegin_LiveRouteIsLimited guards the unified
// server's path: the RouteSpec for POST /api/v1/auth/register/begin carries
// the limiter, so the request past the allowance from one source is refused.
func TestRateLimitSelfRegistrationBegin_LiveRouteIsLimited(t *testing.T) {
	server, _, _, _, cleanup := setupIAMTestServer(t)
	defer cleanup()

	handler := specHandler(t, server, http.MethodPost, registerSelfBeginPath)
	source := uniqueSource()
	for i := range selfRegistrationBeginRateLimit {
		if rec := serveRegisterBegin(handler, source, nil); rec.Code == http.StatusTooManyRequests {
			t.Fatalf("begin %d inside the allowance was rate limited", i+1)
		}
	}
	requireRateLimited(t, serveRegisterBegin(handler, source, nil))
}

// TestRateLimitSelfRegistrationBegin_LegacyRouteIsLimited guards the legacy
// listener's hand-mounted route in IAMHandler.RegisterRoutes, which the
// RouteSpec wrapper does not reach.
func TestRateLimitSelfRegistrationBegin_LegacyRouteIsLimited(t *testing.T) {
	_, _, _, handler, cleanup := setupIAMTestServer(t)
	defer cleanup()

	router := chi.NewRouter()
	handler.RegisterRoutes(router)
	source := uniqueSource()
	for i := range selfRegistrationBeginRateLimit {
		if rec := serveRegisterBegin(router, source, nil); rec.Code == http.StatusTooManyRequests {
			t.Fatalf("begin %d inside the allowance was rate limited", i+1)
		}
	}
	requireRateLimited(t, serveRegisterBegin(router, source, nil))
}
