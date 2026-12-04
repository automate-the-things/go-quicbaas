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

//go:build integration

package helpers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// postStatus POSTs to rawURL with a plain HTTP client and, like postJSON,
// returns an *AuthBadStatusError for a non-2xx status. postJSON itself is not
// used: its client loads the integration CA mount, which exists only inside
// the integration cluster, and this test runs without one.
func postStatus(ctx context.Context, rawURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &AuthBadStatusError{URL: rawURL, Status: resp.StatusCode}
	}
	return nil
}

// TestRetryUnavailable pins that tenant setup retries the server's retryable
// "store unavailable" 503 and never retries any other failure.
func TestRetryUnavailable(t *testing.T) {
	t.Run("503 twice then 200", func(t *testing.T) {
		var requests atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if requests.Add(1) <= 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := retryUnavailable(ctx, func() error { return postStatus(ctx, srv.URL) })
		if err != nil {
			t.Fatalf("retryUnavailable = %v, want nil", err)
		}
		if got := requests.Load(); got != 3 {
			t.Errorf("server saw %d requests, want 3", got)
		}
	})

	t.Run("500 is not retried", func(t *testing.T) {
		var requests atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := retryUnavailable(ctx, func() error { return postStatus(ctx, srv.URL) })
		var bad *AuthBadStatusError
		if !errors.As(err, &bad) || bad.Status != http.StatusInternalServerError {
			t.Fatalf("retryUnavailable = %v, want *AuthBadStatusError with status 500", err)
		}
		if got := requests.Load(); got != 1 {
			t.Errorf("server saw %d requests, want 1", got)
		}
	})
}

func TestWithDefaultDeadline(t *testing.T) {
	t.Run("no deadline gets the default", func(t *testing.T) {
		ctx, cancel := withDefaultDeadline(context.Background(), time.Minute)
		defer cancel()
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Fatal("ctx has no deadline, want the default one")
		}
		if left := time.Until(deadline); left <= 0 || left > time.Minute {
			t.Errorf("deadline in %v, want within 1m", left)
		}
	})

	t.Run("caller deadline is kept", func(t *testing.T) {
		parent, parentCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer parentCancel()
		want, _ := parent.Deadline()
		ctx, cancel := withDefaultDeadline(parent, time.Hour)
		defer cancel()
		got, ok := ctx.Deadline()
		if !ok || !got.Equal(want) {
			t.Errorf("deadline = %v (ok=%v), want the caller's %v", got, ok, want)
		}
	})

	t.Run("always 503 stops at the default deadline", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		const bound = 500 * time.Millisecond
		ctx, cancel := withDefaultDeadline(context.Background(), bound)
		defer cancel()
		start := time.Now()
		err := retryUnavailable(ctx, func() error { return postStatus(ctx, srv.URL) })
		if err == nil {
			t.Fatal("retryUnavailable = nil, want an error once the deadline passes")
		}
		if elapsed := time.Since(start); elapsed > bound+5*time.Second {
			t.Errorf("retryUnavailable returned after %v, want close to %v", elapsed, bound)
		}
	})
}

// TestCreatedOnRetry pins that only a retry's 409 for a body naming its own id
// is a candidate for the caller's own resource.
func TestCreatedOnRetry(t *testing.T) {
	withID := map[string]interface{}{"id": "t-1", "name": "n"}
	tests := []struct {
		name           string
		attempt        int
		status         int
		prevNoResponse bool
		body           interface{}
		wantID         string
		wantOK         bool
	}{
		{"retry 409 map id", 1, http.StatusConflict, true, withID, "t-1", true},
		{"retry 409 string map id", 1, http.StatusConflict, true, map[string]string{"id": "t-2"}, "t-2", true},
		{"first attempt 409", 0, http.StatusConflict, true, withID, "", false},
		{"retry 201", 1, http.StatusCreated, true, withID, "", false},
		{"retry 500", 1, http.StatusInternalServerError, true, withID, "", false},
		{"retry 503", 1, http.StatusServiceUnavailable, true, withID, "", false},
		{"retry 409 nil body", 1, http.StatusConflict, true, nil, "", false},
		{"retry 409 no id", 1, http.StatusConflict, true, map[string]interface{}{"name": "n"}, "", false},
		{"retry 409 empty id", 1, http.StatusConflict, true, map[string]interface{}{"id": ""}, "", false},
		{"retry 409 non-string id", 1, http.StatusConflict, true, map[string]interface{}{"id": 42}, "", false},
		{"retry 409 struct body", 1, http.StatusConflict, true, struct{ ID string }{ID: "t-3"}, "", false},
		{"retry 409 after an answered attempt", 1, http.StatusConflict, false, withID, "", false},
		{"second retry 409 after an answered attempt", 2, http.StatusConflict, false, withID, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, ok := CreatedOnRetry(tt.attempt, tt.status, tt.prevNoResponse, tt.body)
			if id != tt.wantID || ok != tt.wantOK {
				t.Errorf("CreatedOnRetry(%d, %d, %v, %v) = %q, %v; want %q, %v",
					tt.attempt, tt.status, tt.prevNoResponse, tt.body, id, ok, tt.wantID, tt.wantOK)
			}
		})
	}
}

// TestRequestFieldsMatch pins that a resource found on a retry counts as the
// caller's only when it holds every requested field.
func TestRequestFieldsMatch(t *testing.T) {
	got := map[string]interface{}{
		"id":       "t-1",
		"name":     "n",
		"status":   "active",
		"settings": map[string]interface{}{"region": "eu", "tier": "free"},
		"tags":     []interface{}{"a"},
	}
	tests := []struct {
		name string
		req  interface{}
		got  map[string]interface{}
		want bool
	}{
		{"id and name equal", map[string]interface{}{"id": "t-1", "name": "n"}, map[string]interface{}{"id": "t-1", "name": "n"}, true},
		{"got has extra keys", map[string]interface{}{"id": "t-1", "name": "n"}, got, true},
		{"name differs", map[string]interface{}{"id": "t-1", "name": "other"}, got, false},
		{"id missing from got", map[string]interface{}{"id": "t-1", "name": "n"}, map[string]interface{}{"name": "n"}, false},
		{"string map equal", map[string]string{"id": "t-1", "name": "n"}, got, true},
		{"settings subset", map[string]interface{}{"id": "t-1", "settings": map[string]interface{}{"region": "eu"}}, got, true},
		{"settings value differs", map[string]interface{}{"id": "t-1", "settings": map[string]interface{}{"region": "us"}}, got, false},
		{"string slice", map[string]interface{}{"tags": []string{"a"}}, got, true},
		{"nil request", nil, got, false},
		{"empty request", map[string]interface{}{}, got, false},
		{"nil got", map[string]interface{}{"id": "t-1"}, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if ok := RequestFieldsMatch(tt.req, tt.got); ok != tt.want {
				t.Errorf("RequestFieldsMatch(%v, %v) = %v; want %v", tt.req, tt.got, ok, tt.want)
			}
		})
	}
}

// TestProvisionTenant_AlwaysUnavailableStopsAtTheDefaultDeadline: a caller
// with no deadline (AuthDataPlane passes context.Background()) must not
// retry a persistent 503 until the package timeout.
func TestProvisionTenant_AlwaysUnavailableStopsAtTheDefaultDeadline(t *testing.T) {
	// TLS: postJSON's client (NewHTTPClient) speaks HTTPS only.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	trustOnlyForTest(t, srv.Certificate())

	const bound = 500 * time.Millisecond
	old := tenantProvisionRetryTimeout
	tenantProvisionRetryTimeout = bound
	t.Cleanup(func() { tenantProvisionRetryTimeout = old })

	start := time.Now()
	got, err := ProvisionTenant(context.Background(), srv.URL, "t-deadline", "bearer")
	if got != nil {
		t.Errorf("ProvisionTenant = %+v, want nil", got)
	}
	var perr *TenantProvisionError
	if !errors.As(err, &perr) {
		t.Fatalf("ProvisionTenant error = %v, want a *TenantProvisionError", err)
	}
	if perr.Step != "provision" {
		t.Errorf("Step = %q, want %q (err %v)", perr.Step, "provision", err)
	}
	var bad *AuthBadStatusError
	if !errors.As(err, &bad) || bad.Status != http.StatusServiceUnavailable {
		t.Errorf("ProvisionTenant error = %v, want the last 503", err)
	}
	if elapsed := time.Since(start); elapsed > bound+5*time.Second {
		t.Errorf("ProvisionTenant returned after %v, want close to %v", elapsed, bound)
	}
}
