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
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/sealedwindow"
)

// stubBarrier answers the health and version routes and those of go-qrdb's
// barrier client the way a node does: while sealed, status is open to anyone,
// with the body quicbaasd gives, and health answers 503 with the code SEALED.
// Once the node is unsealed and booted in full, status asks for a credential
// (401), health answers 200 and the version is served. A sealed node reports
// only whether it is sealed and initialized, no initialization time. With
// maskedStatus set, status gives that answer while sealed.
type stubBarrier struct {
	maskedStatus int
	mu           sync.Mutex
	sealed       bool
	initialized  bool
	secret       []byte
	posts        []string
	// handover is how many status answers the sealed window still gives,
	// unsealed, after the unseal and before the node boots in full.
	handover int
	// booted records an answer of the node booted in full: the version, or a
	// status that asked for a credential.
	booted bool
}

func (b *stubBarrier) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /health":
		w.WriteHeader(http.StatusOK)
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
		if b.maskedStatus != 0 {
			w.WriteHeader(b.maskedStatus)
			_, _ = w.Write([]byte(`{"sealed":false,"initialized":true}`))
			return
		}
		_, _ = fmt.Fprintf(w, `{"sealed":true,"initialized":%t,"strategy":"","hardware_backed":false,`+
			`"cluster_seal":{"active":false,"sealed":false,"epoch":0}}`+"\n", b.initialized)
	case "GET " + livePath:
		if b.sealed || b.handover > 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"barrier sealed","code":"SEALED"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"alive"}`))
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

// A node whose data directory was never initialised is an error at once, which
// names the node, and no barrier route is called.
func TestUnsealSystemBarrier_NeverInitialisedFailsAtOnce(t *testing.T) {
	b := &stubBarrier{sealed: true}
	start := time.Now()
	err := unsealStub(t, b, "pass-0123456789", 10*time.Second)
	require.ErrorIs(t, err, ErrBarrierNeverInitialised)
	assert.Contains(t, err.Error(), "http://127.0.0.1:")
	assert.Less(t, time.Since(start), 5*time.Second)
	assert.Empty(t, b.posts)
}

func TestUnsealSystemBarrier_RestartUnseals(t *testing.T) {
	b := &stubBarrier{sealed: true, initialized: true, secret: []byte("pass-0123456789")}
	require.NoError(t, unsealStub(t, b, "pass-0123456789", 10*time.Second))
	assert.Equal(t, []string{"unseal"}, b.posts)
}

// After the unseal the sealed window still answers status, unsealed, until
// the node hands over to the full server. That answer is not the end: the
// full surface is not there yet, so the helper waits until the node serves its
// version.
func TestUnsealSystemBarrier_WaitsForTheFullBoot(t *testing.T) {
	b := &stubBarrier{sealed: true, initialized: true, secret: []byte("pass-0123456789"), handover: 2}
	require.NoError(t, unsealStub(t, b, "pass-0123456789", 10*time.Second))
	assert.Equal(t, []string{"unseal"}, b.posts)
	assert.True(t, b.booted, "the helper returned before the node booted in full")
}

func TestUnsealSystemBarrier_WrongPassphraseFails(t *testing.T) {
	b := &stubBarrier{sealed: true, initialized: true, secret: []byte("pass-0123456789")}
	err := unsealStub(t, b, "wrong-passphrase", 2500*time.Millisecond)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "HTTP 500")
	assert.True(t, b.sealed, "a wrong passphrase leaves the barrier sealed")
}

// A node whose health route answers SEALED is sealed, whatever its status route
// says, so the helper does not return as if it were unsealed.
func TestUnsealSystemBarrier_StatusAloneIsNoProof(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusOK} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()
			b := &stubBarrier{sealed: true, initialized: true, maskedStatus: status}
			err := unsealStub(t, b, "pass-0123456789", 1500*time.Millisecond)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.ErrorContains(t, err, "SEALED")
			assert.Empty(t, b.posts)
		})
	}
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
	for _, tc := range []struct {
		name, initializedAt, wantErr string
		initialized                  bool
	}{
		// A node that was never initialised gets no call that carries the secret.
		{"initialize", "0001-01-01T00:00:00Z", ErrBarrierNeverInitialised.Error(), false},
		{"unseal", "2026-12-22T00:00:00Z", "HTTP 500", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/barrier/status"):
					_ = json.NewEncoder(w).Encode(qrdbtransport.BarrierStatusResponse{Sealed: true, Initialized: tc.initialized, InitializedAt: tc.initializedAt})
				case strings.HasSuffix(r.URL.Path, "/barrier/"+tc.name):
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
			assert.Contains(t, err.Error(), tc.wantErr)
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
