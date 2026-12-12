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
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func untrustedCertErr() error {
	return &AuthError{Op: "POST", URL: "https://n2", Cause: errors.New("remote error: tls: unknown certificate authority")}
}

func TestRetryUntilNodeTrusts_WaitsUntilTheNodeAcceptsTheCertificate(t *testing.T) {
	calls := 0
	err := retryUntilNodeTrusts(context.Background(), "https://n2", func() error {
		calls++
		if calls <= 2 {
			return untrustedCertErr()
		}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 3, calls)
}

func TestRetryUntilNodeTrusts_GivesUpAtTheBoundNamingTheNode(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	start := time.Now()
	err := retryUntilNodeTrusts(ctx, "https://n2", func() error { return untrustedCertErr() })
	elapsed := time.Since(start)

	require.Error(t, err)
	var authErr *AuthError
	require.True(t, errors.As(err, &authErr), "error must wrap the last *AuthError: %v", err)
	assert.Contains(t, err.Error(), "https://n2")
	assert.Contains(t, err.Error(), "did not accept the fixture client certificate")
	assert.Less(t, elapsed, 3*time.Second)
}

func TestRetryUntilNodeTrusts_OtherErrorsReturnAtOnce(t *testing.T) {
	cases := map[string]error{
		"bad status":         &AuthBadStatusError{Status: http.StatusUnauthorized},
		"connection refused": errors.New("connection refused"),
		"deadline":           context.DeadlineExceeded,
	}
	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			calls := 0
			err := retryUntilNodeTrusts(context.Background(), "https://n2", func() error {
				calls++
				return want
			})
			assert.Equal(t, want, err)
			assert.True(t, errors.Is(err, want))
			assert.Equal(t, 1, calls)
		})
	}
}

func TestLoginWithPIVCA_RetriesAnUntrustedHandshake(t *testing.T) {
	certPEM, keyPEM := newClientCertPair(t)
	block, _ := pem.Decode(certPEM)
	require.NotNil(t, block)
	clientCert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	trusting := x509.NewCertPool()
	trusting.AddCert(clientCert)
	refusing := x509.NewCertPool()

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/iam/login/piv" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"t","expires_in":60}`))
	}))
	var handshakes atomic.Int32
	server.TLS = &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			pool := trusting
			if handshakes.Add(1) <= 2 {
				pool = refusing
			}
			return &tls.Config{
				Certificates: server.TLS.Certificates,
				MinVersion:   tls.VersionTLS13,
				ClientAuth:   tls.RequireAndVerifyClientCert,
				ClientCAs:    pool,
			}, nil
		},
	}
	server.StartTLS()
	t.Cleanup(server.Close)

	caPath := filepath.Join(t.TempDir(), "ca.pem")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	require.NoError(t, os.WriteFile(caPath, caPEM, 0o600))

	ctx := context.Background()
	var bearer string
	err = retryUntilNodeTrusts(ctx, server.URL, func() error {
		var opErr error
		bearer, _, opErr = postLoginWithCert(ctx, server.URL, certPEM, keyPEM, caPath)
		return opErr
	})
	require.NoError(t, err)
	assert.Equal(t, "t", bearer)
	assert.Equal(t, int32(3), handshakes.Load())
}
