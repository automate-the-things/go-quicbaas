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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubBarrier answers the barrier and health routes the way a node does: while
// sealed, status is open to anyone, with the body quicbaasd gives, and health
// answers 503 with the code SEALED. Once the node is unsealed and booted in
// full, status asks for a credential (401) and health answers 200. A sealed
// node reports only whether it is sealed and initialized, no initialization
// time. With maskedStatus set, status gives that answer while sealed.
type stubBarrier struct {
	maskedStatus int
	mu           sync.Mutex
	sealed       bool
	initialized  bool
	secret       []byte
	strategy     string
	posts        []string
}

func (b *stubBarrier) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/barrier/status":
		if !b.sealed {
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
	case "GET /api/v1/health/live":
		if b.sealed {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"barrier sealed","code":"SEALED"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"alive"}`))
	case "POST /api/v1/barrier/initialize":
		b.posts = append(b.posts, "initialize")
		var req qrdbtransport.BarrierInitializeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || b.initialized {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		b.initialized, b.sealed, b.secret, b.strategy = true, false, req.Secret, req.BarrierStrategy
		w.WriteHeader(http.StatusNoContent)
	case "POST /api/v1/barrier/unseal":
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

// A first start initialises the barrier, after which status asks for a
// credential and health answers 200: the node is unsealed, not a failure to
// retry.
func TestUnsealSystemBarrier_FirstStartInitialises(t *testing.T) {
	b := &stubBarrier{sealed: true}
	require.NoError(t, unsealStub(t, b, "pass-0123456789", 10*time.Second))
	assert.Equal(t, []string{"initialize"}, b.posts)
	assert.Equal(t, "passphrase", b.strategy)
	assert.Equal(t, []byte("pass-0123456789"), b.secret)
}

func TestUnsealSystemBarrier_RestartUnseals(t *testing.T) {
	b := &stubBarrier{sealed: true, initialized: true, secret: []byte("pass-0123456789")}
	require.NoError(t, unsealStub(t, b, "pass-0123456789", 10*time.Second))
	assert.Equal(t, []string{"unseal"}, b.posts)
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

func TestSealPassphrase_UnsetIsAnError(t *testing.T) {
	t.Setenv(SealPassphraseEnv, "")
	_, err := SealPassphrase()
	require.Error(t, err)
	t.Setenv(SealPassphraseEnv, "pass-0123456789")
	got, err := SealPassphrase()
	require.NoError(t, err)
	assert.Equal(t, []byte("pass-0123456789"), got)
}
