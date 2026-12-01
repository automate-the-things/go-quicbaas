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

// TestCreatedOnRetry pins that only a retry's 409 for a body naming its own id
// is a candidate for the caller's own resource.
func TestCreatedOnRetry(t *testing.T) {
	withID := map[string]interface{}{"id": "t-1", "name": "n"}
	tests := []struct {
		name    string
		attempt int
		status  int
		body    interface{}
		wantID  string
		wantOK  bool
	}{
		{"retry 409 map id", 1, http.StatusConflict, withID, "t-1", true},
		{"retry 409 string map id", 1, http.StatusConflict, map[string]string{"id": "t-2"}, "t-2", true},
		{"first attempt 409", 0, http.StatusConflict, withID, "", false},
		{"retry 201", 1, http.StatusCreated, withID, "", false},
		{"retry 500", 1, http.StatusInternalServerError, withID, "", false},
		{"retry 503", 1, http.StatusServiceUnavailable, withID, "", false},
		{"retry 409 nil body", 1, http.StatusConflict, nil, "", false},
		{"retry 409 no id", 1, http.StatusConflict, map[string]interface{}{"name": "n"}, "", false},
		{"retry 409 empty id", 1, http.StatusConflict, map[string]interface{}{"id": ""}, "", false},
		{"retry 409 non-string id", 1, http.StatusConflict, map[string]interface{}{"id": 42}, "", false},
		{"retry 409 struct body", 1, http.StatusConflict, struct{ ID string }{ID: "t-3"}, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, ok := CreatedOnRetry(tt.attempt, tt.status, tt.body)
			if id != tt.wantID || ok != tt.wantOK {
				t.Errorf("CreatedOnRetry(%d, %d, %v) = %q, %v; want %q, %v",
					tt.attempt, tt.status, tt.body, id, ok, tt.wantID, tt.wantOK)
			}
		})
	}
}
