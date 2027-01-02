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
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/sealedwindow"
)

// stubBarrier answers the routes of go-qrdb's barrier client the way a node
// does: status is open to anyone while sealed and asks for a credential (401)
// once the node is unsealed and booted in full, and the version is served from
// then on only.
type stubBarrier struct {
	mu          sync.Mutex
	sealed      bool
	initialized bool
	secret      []byte
	strategy    string
	posts       []string
	// handover is how many status answers the sealed window still gives,
	// unsealed, after the unseal and before the node boots in full.
	handover int
	// booted records an answer of the node booted in full: the version, or a
	// status that asked for a credential.
	booted bool
	// health is the answer of the health probe; zero is 200.
	health int
}

// stubState is what a test reads of a stubBarrier.
type stubState struct {
	sealed   bool
	booted   bool
	secret   []byte
	strategy string
	posts    []string
}

// state copies the stub's fields under the mutex the handler writes them
// under: the server still runs when a test reads them.
func (b *stubBarrier) state() stubState {
	b.mu.Lock()
	defer b.mu.Unlock()
	return stubState{
		sealed: b.sealed, booted: b.booted, strategy: b.strategy,
		secret: bytes.Clone(b.secret), posts: slices.Clone(b.posts),
	}
}

func (b *stubBarrier) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /health":
		w.WriteHeader(cmp.Or(b.health, http.StatusOK))
	case "GET " + bootedPath:
		if b.sealed || b.handover > 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		b.booted = true
		_, _ = io.WriteString(w, `{"version":"dev"}`)
	case "GET /v1/barrier/status":
		if !b.sealed && b.handover > 0 {
			b.handover--
			_ = json.NewEncoder(w).Encode(qrdbtransport.BarrierStatusResponse{Sealed: false, InitializedAt: "2026-12-22T00:00:00Z"})
			return
		}
		if !b.sealed {
			b.booted = true
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		st := qrdbtransport.BarrierStatusResponse{Sealed: true, InitializedAt: "0001-01-01T00:00:00Z"}
		if b.initialized {
			st.InitializedAt = "2026-12-22T00:00:00Z"
		}
		_ = json.NewEncoder(w).Encode(st)
	case "POST /v1/barrier/initialize":
		b.posts = append(b.posts, "initialize")
		var req qrdbtransport.BarrierInitializeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || b.initialized {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		b.initialized, b.sealed, b.secret, b.strategy = true, false, req.Secret, req.BarrierStrategy
		w.WriteHeader(http.StatusNoContent)
	case "POST /v1/barrier/unseal":
		b.posts = append(b.posts, "unseal")
		var req qrdbtransport.BarrierUnsealRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !bytes.Equal(req.Secret, b.secret) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		b.sealed = false
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func unsealStub(t *testing.T, b *stubBarrier, passphrase string, timeout time.Duration) error {
	t.Helper()
	srv := httptest.NewServer(b)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return UnsealSystemBarrier(ctx, srv.Client(), srv.URL, []byte(passphrase))
}

// A first start initialises the barrier, after which the node serves its
// version: that answer means booted, not a failure to retry.
func TestUnsealSystemBarrier_FirstStartInitialises(t *testing.T) {
	b := &stubBarrier{sealed: true}
	require.NoError(t, unsealStub(t, b, "pass-0123456789", 10*time.Second))
	got := b.state()
	assert.Equal(t, []string{"initialize"}, got.posts)
	assert.Equal(t, "passphrase", got.strategy)
	assert.Equal(t, []byte("pass-0123456789"), got.secret)
}

// A sealed voter without a leader answers the health probe 503. The helper
// still asks for the barrier status, and initialises or unseals the barrier.
func TestUnsealSystemBarrier_HealthProbeUnavailable(t *testing.T) {
	for _, tc := range []struct {
		post string
		stub *stubBarrier
	}{
		{"initialize", &stubBarrier{sealed: true, health: http.StatusServiceUnavailable}},
		{"unseal", &stubBarrier{
			sealed: true, initialized: true, secret: []byte("pass-0123456789"), health: http.StatusServiceUnavailable,
		}},
	} {
		t.Run(tc.post, func(t *testing.T) {
			t.Parallel()
			require.NoError(t, unsealStub(t, tc.stub, "pass-0123456789", 10*time.Second))
			assert.Equal(t, []string{tc.post}, tc.stub.state().posts)
		})
	}
}

// Any other failure of the health probe stays an error of the connect: the
// helper asks nothing of the barrier.
func TestUnsealSystemBarrier_HealthProbeFails(t *testing.T) {
	b := &stubBarrier{sealed: true, health: http.StatusInternalServerError}
	err := unsealStub(t, b, "pass-0123456789", 1500*time.Millisecond)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "barrier client: ")
	assert.Empty(t, b.state().posts)
}

func TestUnsealSystemBarrier_RestartUnseals(t *testing.T) {
	b := &stubBarrier{sealed: true, initialized: true, secret: []byte("pass-0123456789")}
	require.NoError(t, unsealStub(t, b, "pass-0123456789", 10*time.Second))
	assert.Equal(t, []string{"unseal"}, b.state().posts)
}

// After the unseal the sealed window still answers status, unsealed, until
// the node hands over to the full server. That answer is not the end: the
// full surface is not there yet, so the helper waits until the node serves its
// version.
func TestUnsealSystemBarrier_WaitsForTheFullBoot(t *testing.T) {
	b := &stubBarrier{sealed: true, initialized: true, secret: []byte("pass-0123456789"), handover: 2}
	require.NoError(t, unsealStub(t, b, "pass-0123456789", 10*time.Second))
	got := b.state()
	assert.Equal(t, []string{"unseal"}, got.posts)
	assert.True(t, got.booted, "the helper returned before the node booted in full")
}

func TestUnsealSystemBarrier_WrongPassphraseFails(t *testing.T) {
	b := &stubBarrier{sealed: true, initialized: true, secret: []byte("pass-0123456789")}
	err := unsealStub(t, b, "wrong-passphrase", 2500*time.Millisecond)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "HTTP 500")
	assert.True(t, b.state().sealed, "a wrong passphrase leaves the barrier sealed")
}

// Only a positive answer means unsealed. A node that refuses the status route,
// has no such route or is not ready says nothing about its barrier, so the
// helper keeps asking until its context ends.
func TestUnsealSystemBarrier_OnlyAPositiveAnswerIsUnsealed(t *testing.T) {
	for _, code := range []int{
		http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusServiceUnavailable,
	} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/health" { // the barrier client connects to a node that is up
					w.WriteHeader(http.StatusOK)
					return
				}
				w.WriteHeader(code)
			}))
			t.Cleanup(srv.Close)
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			defer cancel()

			err := UnsealSystemBarrier(ctx, srv.Client(), srv.URL, []byte("pass-0123456789"))
			require.Error(t, err, "HTTP %d is not a positive answer", code)
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Contains(t, err.Error(), fmt.Sprintf("HTTP %d", code))
		})
	}
}

// bootedPath says a node is unsealed only while the sealed window's allowlist,
// whose entries ending in "/" are prefixes, does not serve it.
func TestBootedPath_IsNotServedSealed(t *testing.T) {
	for _, allowed := range sealedwindow.RESTAllowlist() {
		if allowed == bootedPath || (strings.HasSuffix(allowed, "/") && strings.HasPrefix(bootedPath, allowed)) {
			t.Errorf("a sealed node serves %s (allowlist entry %s)", bootedPath, allowed)
		}
	}
}

// The secret stays out of the error text, also when the node's answer repeats
// the request.
func TestUnsealSystemBarrier_SecretStaysOutOfTheError(t *testing.T) {
	const passphrase = "pass-0123456789"
	for _, tc := range []struct{ name, initializedAt string }{
		{"initialize", "0001-01-01T00:00:00Z"},
		{"unseal", "2026-12-22T00:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var posts atomic.Int32 // the POSTs whose answer repeated the secret
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/health":
					w.WriteHeader(http.StatusOK)
				case strings.HasSuffix(r.URL.Path, "/barrier/status"):
					_ = json.NewEncoder(w).Encode(qrdbtransport.BarrierStatusResponse{Sealed: true, InitializedAt: tc.initializedAt})
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/barrier/"+tc.name):
					posts.Add(1)
					body, _ := io.ReadAll(r.Body)
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = fmt.Fprintf(w, "%s %s", body, passphrase)
				default:
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			}))
			t.Cleanup(srv.Close)
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			defer cancel()

			err := UnsealSystemBarrier(ctx, srv.Client(), srv.URL, []byte(passphrase))
			require.Error(t, err)
			require.Positive(t, posts.Load(), "the %s never reached its handler, so nothing repeated the secret", tc.name)
			assert.Contains(t, err.Error(), "HTTP 500")
			assert.NotContains(t, err.Error(), passphrase)
			assert.NotContains(t, err.Error(), base64.StdEncoding.EncodeToString([]byte(passphrase)))
		})
	}
}

func TestSealPassphrase_UnsetIsAnError(t *testing.T) {
	t.Setenv(SealPassphraseEnv, "")
	_, err := SealPassphrase()
	require.Error(t, err)
	t.Setenv(SealPassphraseEnv, "pass-0123456789")
	got, err := SealPassphrase()
	require.NoError(t, err)
	assert.Equal(t, []byte("pass-0123456789"), got)
}
