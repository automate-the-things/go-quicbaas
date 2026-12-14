package distribution_test

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry/distribution"
)

const nodeWorkloadID = "spiffe://example.org/tenant/t1/svc/pusher"

func nodeHandler(t *testing.T, allowUnattested bool) http.Handler {
	t.Helper()
	h, err := distribution.NewNodeRegistryHandler(distribution.NodeRegistryConfig{
		Objects:         newWireObjects(t),
		TrustDomain:     "example.org",
		AllowUnattested: allowUnattested,
	})
	require.NoError(t, err)
	return h
}

func nodeRequest(t *testing.T, method, target string, body []byte) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	u, err := url.Parse(nodeWorkloadID)
	require.NoError(t, err)
	req.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{URIs: []*url.URL{u}}}}}
	return req
}

func nodeServe(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestNodeRegistryHandler_NoIdentityIs401(t *testing.T) {
	rec := nodeServe(nodeHandler(t, false), httptest.NewRequest(http.MethodGet, "/v2/", nil))
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
}

func TestNodeRegistryHandler_UnattestedIs403ByDefault(t *testing.T) {
	h := nodeHandler(t, false)
	rec := nodeServe(h, nodeRequest(t, http.MethodGet, "/v2/", nil))
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	// Attestation is required, so the challenge route is mounted.
	rec = nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/_attestation/challenge", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestNodeRegistryHandler_AllowUnattestedStoresBlobsInObjectStorage(t *testing.T) {
	h := nodeHandler(t, true)
	rec := nodeServe(h, nodeRequest(t, http.MethodGet, "/v2/", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	layer := []byte("node registry layer")
	sum := sha256.Sum256(layer)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	rec = nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/apps/web/blobs/uploads/?digest="+digest, layer))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = nodeServe(h, nodeRequest(t, http.MethodGet, "/v2/apps/web/blobs/"+digest, nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, layer, rec.Body.Bytes())
}

// TestNodeRegistryHandler_RequireEncryptedLayers checks that a node with
// RequireEncryptedLayers answers a /v2 manifest PUT that lists a plain layer
// with 400 MANIFEST_INVALID and stores one whose layer is in the ocicrypt
// encrypted-layer format.
func TestNodeRegistryHandler_RequireEncryptedLayers(t *testing.T) {
	h, err := distribution.NewNodeRegistryHandler(distribution.NodeRegistryConfig{
		Objects:                newWireObjects(t),
		TrustDomain:            "example.org",
		AllowUnattested:        true,
		RequireEncryptedLayers: true,
	})
	require.NoError(t, err)

	digestOf := func(b []byte) string {
		sum := sha256.Sum256(b)
		return "sha256:" + hex.EncodeToString(sum[:])
	}
	layer := []byte("node registry layer ciphertext")
	config := []byte(`{"os":"linux"}`)
	for _, b := range [][]byte{layer, config} {
		rec := nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/apps/web/blobs/uploads/?digest="+digestOf(b), b))
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	}
	manifest := func(layerType string) []byte {
		return []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",`+
			`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},`+
			`"layers":[{"mediaType":%q,"digest":%q,"size":%d}]}`,
			digestOf(config), len(config), layerType, digestOf(layer), len(layer)))
	}
	put := func(tag, layerType string) *httptest.ResponseRecorder {
		req := nodeRequest(t, http.MethodPut, "/v2/apps/web/manifests/"+tag, manifest(layerType))
		req.Header.Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		return nodeServe(h, req)
	}

	rec := put("plain", "application/vnd.oci.image.layer.v1.tar+gzip")
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "MANIFEST_INVALID")

	rec = put("enc", "application/vnd.oci.image.layer.v1.tar+gzip+encrypted")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
}

// TestNodeRegistryHandler_SHA512ContentAddresses checks that the algorithm
// of a content address is the identifier its digest carries: blobs and a
// manifest pushed under SHA-512 digests are stored, verified and served
// under those digests, and a digest naming an algorithm the registry does
// not accept is 400 DIGEST_INVALID.
func TestNodeRegistryHandler_SHA512ContentAddresses(t *testing.T) {
	h := nodeHandler(t, true)
	digestOf := func(b []byte) string {
		sum := sha512.Sum512(b)
		return "sha512:" + hex.EncodeToString(sum[:])
	}
	layer := []byte("sha512 layer")
	config := []byte(`{"os":"linux"}`)
	for _, b := range [][]byte{layer, config} {
		rec := nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/apps/web/blobs/uploads/?digest="+digestOf(b), b))
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		require.Equal(t, digestOf(b), rec.Header().Get("Docker-Content-Digest"))
	}
	rec := nodeServe(h, nodeRequest(t, http.MethodGet, "/v2/apps/web/blobs/"+digestOf(layer), nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, layer, rec.Body.Bytes())

	// Content is checked under the algorithm its claimed digest names.
	rec = nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/apps/web/blobs/uploads/?digest="+digestOf([]byte("other")), layer))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "DIGEST_INVALID")
	rec = nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/apps/web/blobs/uploads/?digest=sha384:"+strings.Repeat("a", 96), layer))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "DIGEST_INVALID")

	manifest := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",`+
		`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},`+
		`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":%d}]}`,
		digestOf(config), len(config), digestOf(layer), len(layer)))
	ref := digestOf(manifest)
	req := nodeRequest(t, http.MethodPut, "/v2/apps/web/manifests/"+ref, manifest)
	req.Header.Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
	rec = nodeServe(h, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Equal(t, ref, rec.Header().Get("Docker-Content-Digest"))

	for _, method := range []string{http.MethodHead, http.MethodGet} {
		rec = nodeServe(h, nodeRequest(t, method, "/v2/apps/web/manifests/"+ref, nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, ref, rec.Header().Get("Docker-Content-Digest"), method)
	}
	require.Equal(t, manifest, rec.Body.Bytes())

	rec = nodeServe(h, nodeRequest(t, http.MethodGet, "/v2/apps/web/referrers/"+ref, nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = nodeServe(h, nodeRequest(t, http.MethodGet, "/v2/apps/web/referrers/sha384:"+strings.Repeat("a", 96), nil))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

func TestNodeRegistryHandler_RefusesMissingConfig(t *testing.T) {
	_, err := distribution.NewNodeRegistryHandler(distribution.NodeRegistryConfig{TrustDomain: "example.org"})
	require.Error(t, err)
	_, err = distribution.NewNodeRegistryHandler(distribution.NodeRegistryConfig{Objects: newWireObjects(t)})
	require.Error(t, err)
}
