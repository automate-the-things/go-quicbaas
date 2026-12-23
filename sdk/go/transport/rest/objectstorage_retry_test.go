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
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// flakyObjectsServer answers the first request with 503 and every later one
// as fakeObjectsServer does, counting the requests.
func flakyObjectsServer(t *testing.T, requests *int) http.HandlerFunc {
	var seen []objectStorageSeen
	serve := fakeObjectsServer(t, &seen)
	return func(w http.ResponseWriter, r *http.Request) {
		*requests++
		if *requests == 1 {
			writeOSJSON(t, w, http.StatusServiceUnavailable, map[string]string{"error": "store warming up"})
			return
		}
		serve(w, r)
	}
}

func newRetryingObjectClient(t *testing.T, handler http.HandlerFunc) objectstorage.Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	tr, err := New(&transport.Config{
		Address: srv.URL, MaxRetries: 2, RetryBackoff: time.Millisecond, MaxRetryBackoff: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return objectstorage.NewClient(tr)
}

// Object reads follow the transport's retry policy: a transient 503 is
// retried and the read succeeds, as any other verb's would.
func TestObjectStorageReadsRetryTransientFailures(t *testing.T) {
	ctx := context.Background()
	reads := map[string]func(objectstorage.Client) error{
		"GetObject": func(c objectstorage.Client) error {
			_, err := c.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a/b"})
			return err
		},
		"HeadObject": func(c objectstorage.Client) error {
			_, err := c.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:a/b"})
			return err
		},
		"ListObjects": func(c objectstorage.Client) error {
			_, err := c.ListObjects(ctx, &objectstorage.ListObjectsRequest{})
			return err
		},
		"ListByTenant": func(c objectstorage.Client) error {
			_, err := c.ListByTenant(ctx, &objectstorage.ListByTenantRequest{TenantID: "acme"})
			return err
		},
	}
	for name, read := range reads {
		t.Run(name, func(t *testing.T) {
			requests := 0
			client := newRetryingObjectClient(t, flakyObjectsServer(t, &requests))
			if err := read(client); err != nil {
				t.Fatalf("%s after one transient failure: %v", name, err)
			}
			if requests != 2 {
				t.Errorf("%s sent %d requests, want 2 (one failed, one retried)", name, requests)
			}
		})
	}
}

// Writes are sent once: a retried put would store another version.
func TestObjectStorageWritesAreNotRetried(t *testing.T) {
	ctx := context.Background()
	requests := 0
	client := newRetryingObjectClient(t, flakyObjectsServer(t, &requests))
	if _, err := client.PutObject(ctx, &objectstorage.PutObjectRequest{Key: "docs:a/b", Value: []byte("data")}); err == nil {
		t.Fatal("PutObject succeeded through a 503, want the error")
	}
	if requests != 1 {
		t.Errorf("PutObject sent %d requests, want 1", requests)
	}
}

// MaxRetries counts retries after the first attempt: 0 sends one request
// and 3 sends four. 0 is not replaced by a default.
func TestObjectStorageGetObjectMaxRetries(t *testing.T) {
	for _, tc := range []struct {
		maxRetries int
		want       int64
	}{{0, 1}, {3, 4}} {
		var requests atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			writeOSJSON(t, w, http.StatusServiceUnavailable, map[string]string{"error": "store unavailable"})
		}))
		tr, err := New(&transport.Config{
			Address: srv.URL, MaxRetries: tc.maxRetries, RetryBackoff: time.Millisecond, MaxRetryBackoff: time.Millisecond,
		})
		if err != nil {
			srv.Close()
			t.Fatalf("New: %v", err)
		}
		_, err = objectstorage.NewClient(tr).GetObject(context.Background(), &objectstorage.GetObjectRequest{Key: "docs:a/b"})
		_ = tr.Close()
		srv.Close()
		if err == nil {
			t.Fatalf("MaxRetries %d: GetObject succeeded against an unavailable server", tc.maxRetries)
		}
		if got := requests.Load(); got != tc.want {
			t.Errorf("MaxRetries %d: GetObject sent %d requests, want %d", tc.maxRetries, got, tc.want)
		}
	}
}
