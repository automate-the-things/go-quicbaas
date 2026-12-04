// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-or-later

package distribution_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry/distribution"
)

// wireRegistryWithLimits is wireRegistryAndBackend with the /v2 limits
// set: the real registry over object storage behind the real handler.
func wireRegistryWithLimits(t *testing.T, limits distribution.OCIDistLimits) (http.Handler, *ociregistry.Registry) {
	t.Helper()
	storage := newWireObjectStorage(t)
	cfg := ociregistry.DefaultRegistryConfig()
	cfg.TLS.Enabled = false
	cfg.Storage.Encrypted = false
	cfg.Encryption.EncryptByDefault = false
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	reg, err := ociregistry.NewRegistry(cfg, logger, ociregistry.WithStorage(storage))
	require.NoError(t, err)
	t.Cleanup(func() { _ = reg.Close() })

	auth, err := ociregistry.NewRegistryAuthHandler(wireAttestor{}, wirePolicy{}, &wireSessions{})
	require.NoError(t, err)

	h, err := distribution.NewRegistryHandler(distribution.RegistryHandlerConfig{
		Logger:  logger,
		Backend: reg,
		Identity: func(*http.Request) (string, bool) {
			return "spiffe://example.test/workload/wire", true
		},
		Auth:        auth,
		Attestation: &ociregistry.RegistryAttestationConfig{RequireAttestation: false},
		Limits:      limits,
	})
	require.NoError(t, err)
	return h, reg
}

func putWireBlob(t *testing.T, reg *ociregistry.Registry, name string, n int, fill byte) (string, []byte) {
	t.Helper()
	content := bytes.Repeat([]byte{fill}, n)
	sum := sha256.Sum256(content)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	require.NoError(t, reg.PutBlob(context.Background(), name, digest, content))
	return digest, content
}

func serve(h http.Handler, method, target string, body []byte, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestGetBlob_ReservesInFlightBytes(t *testing.T) {
	h, reg := wireRegistryWithLimits(t, distribution.OCIDistLimits{MaxInFlightBytes: 1 << 20})
	big, _ := putWireBlob(t, reg, "apps/web", 2<<20, 0x01)
	small, smallContent := putWireBlob(t, reg, "apps/web", 512<<10, 0x02)

	rec := serve(h, http.MethodGet, "/v2/apps/web/blobs/"+big, nil, nil)
	require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "TOOMANYREQUESTS")

	for i := 0; i < 2; i++ {
		rec = serve(h, http.MethodGet, "/v2/apps/web/blobs/"+small, nil, nil)
		require.Equal(t, http.StatusOK, rec.Code, "GET %d: %s", i, rec.Body.String())
		require.True(t, bytes.Equal(smallContent, rec.Body.Bytes()), "GET %d served other bytes", i)
	}
}

func TestHeadBlob_ReportsSizeWithoutReserving(t *testing.T) {
	h, reg := wireRegistryWithLimits(t, distribution.OCIDistLimits{MaxInFlightBytes: 1 << 20})
	big, _ := putWireBlob(t, reg, "apps/web", 2<<20, 0x03)

	rec := serve(h, http.MethodHead, "/v2/apps/web/blobs/"+big, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "2097152", rec.Header().Get("Content-Length"))
	require.Equal(t, big, rec.Header().Get("Docker-Content-Digest"))

	rec = serve(h, http.MethodHead, "/v2/apps/other/blobs/"+big, nil, nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
}
