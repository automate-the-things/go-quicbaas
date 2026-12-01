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
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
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
		err := retryUnavailable(ctx, "test op", func() error { return postStatus(ctx, srv.URL) })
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
		err := retryUnavailable(ctx, "test op", func() error { return postStatus(ctx, srv.URL) })
		var bad *AuthBadStatusError
		if !errors.As(err, &bad) || bad.Status != http.StatusInternalServerError {
			t.Fatalf("retryUnavailable = %v, want *AuthBadStatusError with status 500", err)
		}
		if got := requests.Load(); got != 1 {
			t.Errorf("server saw %d requests, want 1", got)
		}
	})
}

func TestRetryUnavailableLogsEachRetry(t *testing.T) {
	var buf bytes.Buffer
	oldOut, oldFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	t.Cleanup(func() {
		log.SetOutput(oldOut)
		log.SetFlags(oldFlags)
	})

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
	const op = "test op t1"
	if err := retryUnavailable(ctx, op, func() error { return postStatus(ctx, srv.URL) }); err != nil {
		t.Fatalf("retryUnavailable = %v, want nil", err)
	}

	var retries int
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, "store unavailable (503), retrying") && strings.Contains(line, op) {
			retries++
		}
	}
	if retries != 2 {
		t.Errorf("logged %d retry lines, want 2; log:\n%s", retries, buf.String())
	}
}
