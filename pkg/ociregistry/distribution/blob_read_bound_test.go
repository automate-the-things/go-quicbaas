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
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	// Encryption by default stays on, as on a node: the fake KMS seals.
	reg, err := ociregistry.NewRegistry(cfg, logger, ociregistry.WithStorage(storage), ociregistry.WithKMS(newFakeKMS()))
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

func TestPutManifest_V2RefusesSignatureAnnotations(t *testing.T) {
	h, reg := wireRegistryWithLimits(t, distribution.OCIDistLimits{})
	config := []byte(`{}`)
	sum := sha256.Sum256(config)
	configDigest := "sha256:" + hex.EncodeToString(sum[:])
	require.NoError(t, reg.PutBlob(context.Background(), "apps/web", configDigest, config))

	manifest := func(annotations string) []byte {
		return []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",` +
			`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + configDigest + `","size":2},` +
			`"layers":[]` + annotations + `}`)
	}
	header := map[string]string{"Content-Type": "application/vnd.oci.image.manifest.v1+json"}

	signed := manifest(`,"annotations":{"` + ociregistry.ManifestAnnotationSigned + `":"true","` +
		ociregistry.ManifestAnnotationSigningKeyID + `":"attacker-key"}`)
	rec := serve(h, http.MethodPut, "/v2/apps/web/manifests/v1", signed, header)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "MANIFEST_INVALID")

	rec = serve(h, http.MethodGet, "/v2/apps/web/manifests/v1", nil, nil)
	require.Equal(t, http.StatusNotFound, rec.Code, "the refused manifest was not stored")

	rec = serve(h, http.MethodPut, "/v2/apps/web/manifests/v1", manifest(""), header)
	require.Equal(t, http.StatusCreated, rec.Code, "the same manifest without signature annotations is stored: %s", rec.Body.String())
}

func TestListTags_UnknownRepositoryOnTheWireRegistry(t *testing.T) {
	h, _ := wireRegistryWithLimits(t, distribution.OCIDistLimits{})
	rec := serve(h, http.MethodGet, "/v2/apps/missing/tags/list", nil, nil)
	// The registry lists tags by scanning manifests, so an unknown
	// repository has no tags rather than a lookup error.
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"tags":[]`)
}
