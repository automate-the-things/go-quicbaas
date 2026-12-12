package distribution_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
)

func wireDigest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// An image pushed through Registry.Push is served whole by /v2/: the
// manifest by tag and by digest, and every layer blob.
func TestRegistryPush_PullsThroughDistribution(t *testing.T) {
	h, reg := wireRegistryAndBackend(t)
	layer := []byte("pushed layer")
	layerDigest := wireDigest(layer)
	img := &ociregistry.Image{
		Manifest: &ociregistry.ImageManifest{
			SchemaVersion: 2,
			MediaType:     "application/vnd.oci.image.manifest.v1+json",
			Layers: []ociregistry.Descriptor{{
				MediaType: "application/vnd.oci.image.layer.v1.tar",
				Digest:    layerDigest,
				Size:      int64(len(layer)),
			}},
		},
		Layers: []ociregistry.Layer{{
			MediaType: "application/vnd.oci.image.layer.v1.tar",
			Digest:    layerDigest,
			Size:      int64(len(layer)),
			Content:   layer,
		}},
	}
	require.NoError(t, reg.Push(context.Background(), "apps/web:v1", img, ociregistry.PushOptions{}))

	get := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Accept", "application/vnd.oci.image.manifest.v1+json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	byTag := get(http.MethodGet, "/v2/apps/web/manifests/v1")
	require.Equal(t, http.StatusOK, byTag.Code, byTag.Body.String())
	manifestDigest := wireDigest(byTag.Body.Bytes())
	require.Equal(t, http.StatusOK, get(http.MethodHead, "/v2/apps/web/manifests/v1").Code)

	byDigest := get(http.MethodGet, "/v2/apps/web/manifests/"+manifestDigest)
	require.Equal(t, http.StatusOK, byDigest.Code, byDigest.Body.String())
	body, err := io.ReadAll(byDigest.Body)
	require.NoError(t, err)
	require.Equal(t, manifestDigest, wireDigest(body))
	require.Equal(t, http.StatusOK, get(http.MethodHead, "/v2/apps/web/manifests/"+manifestDigest).Code)

	blob := get(http.MethodGet, "/v2/apps/web/blobs/"+layerDigest)
	require.Equal(t, http.StatusOK, blob.Code, blob.Body.String())
	require.Equal(t, layer, blob.Body.Bytes())
	require.Equal(t, http.StatusOK, get(http.MethodHead, "/v2/apps/web/blobs/"+layerDigest).Code)
}
