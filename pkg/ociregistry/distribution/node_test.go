package distribution_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry/distribution"
)

// nodeWorkloadID is tenant t1's workload: the tenant is the trust domain of
// its SPIFFE ID and the first subject OU of its leaf.
const nodeWorkloadID = "spiffe://t1/svc/pusher"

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
	return nodeRequestAs(t, nodeWorkloadID, method, target, body)
}

// nodeRequestAs is nodeRequest made by the workload id.
func nodeRequestAs(t *testing.T, id, method, target string, body []byte) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	u, err := url.Parse(id)
	require.NoError(t, err)
	// The leaf names its tenant, the SPIFFE ID's trust domain, as its first
	// subject OU.
	leaf := &x509.Certificate{Subject: pkix.Name{OrganizationalUnit: []string{u.Host}}, URIs: []*url.URL{u}}
	req.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{leaf}}}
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
	rec = nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/t1/web/blobs/uploads/?digest="+digest, layer))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = nodeServe(h, nodeRequest(t, http.MethodGet, "/v2/t1/web/blobs/"+digest, nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, layer, rec.Body.Bytes())
}

// TestNodeRegistryHandler_TenantScopesRepositories checks that a workload
// reaches only its own tenant's repositories: a workload of tenant t2 is
// refused with 403 DENIED when it pulls, pushes to or deletes from a
// repository of tenant t1, and is refused the catalog, while t1's own
// workload is served.
func TestNodeRegistryHandler_TenantScopesRepositories(t *testing.T) {
	const otherID = "spiffe://t2/svc/intruder"
	h := nodeHandler(t, true)
	layer := []byte("tenant t1 layer")
	sum := sha256.Sum256(layer)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	rec := nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/t1/web/blobs/uploads/?digest="+digest, layer))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	manifest := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",` +
		`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + digest + `","size":` + fmt.Sprint(len(layer)) + `},"layers":[]}`)
	req := nodeRequest(t, http.MethodPut, "/v2/t1/web/manifests/latest", manifest)
	req.Header.Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
	rec = nodeServe(h, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	refused := []struct{ method, target string }{
		{http.MethodGet, "/v2/t1/web/blobs/" + digest},
		{http.MethodHead, "/v2/t1/web/blobs/" + digest},
		{http.MethodGet, "/v2/t1/web/manifests/latest"},
		{http.MethodGet, "/v2/t1/web/tags/list"},
		{http.MethodGet, "/v2/t1/web/referrers/" + digest},
		{http.MethodPut, "/v2/t1/web/manifests/latest"},
		{http.MethodDelete, "/v2/t1/web/manifests/latest"},
		{http.MethodPost, "/v2/t1/web/blobs/uploads/"},
		{http.MethodGet, "/v2/t1x/web/manifests/latest"},
		{http.MethodGet, "/v2/_catalog"},
	}
	for _, c := range refused {
		var body []byte
		if c.method == http.MethodPut {
			body = manifest
		}
		rec = nodeServe(h, nodeRequestAs(t, otherID, c.method, c.target, body))
		require.Equal(t, http.StatusForbidden, rec.Code, "%s %s: %s", c.method, c.target, rec.Body.String())
	}
	// t2's own repository and the version check are served.
	rec = nodeServe(h, nodeRequestAs(t, otherID, http.MethodGet, "/v2/", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = nodeServe(h, nodeRequestAs(t, otherID, http.MethodGet, "/v2/t2/web/tags/list", nil))
	require.NotEqual(t, http.StatusForbidden, rec.Code, rec.Body.String())

	// The tag t1 pushed still names t1's manifest, and t1 still reads it.
	rec = nodeServe(h, nodeRequest(t, http.MethodGet, "/v2/t1/web/manifests/latest", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, manifest, rec.Body.Bytes())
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
		rec := nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/t1/web/blobs/uploads/?digest="+digestOf(b), b))
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	}
	manifest := func(layerType string) []byte {
		return []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",`+
			`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},`+
			`"layers":[{"mediaType":%q,"digest":%q,"size":%d}]}`,
			digestOf(config), len(config), layerType, digestOf(layer), len(layer)))
	}
	put := func(tag, layerType string) *httptest.ResponseRecorder {
		req := nodeRequest(t, http.MethodPut, "/v2/t1/web/manifests/"+tag, manifest(layerType))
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
		rec := nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/t1/web/blobs/uploads/?digest="+digestOf(b), b))
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		require.Equal(t, digestOf(b), rec.Header().Get("Docker-Content-Digest"))
	}
	rec := nodeServe(h, nodeRequest(t, http.MethodGet, "/v2/t1/web/blobs/"+digestOf(layer), nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, layer, rec.Body.Bytes())

	// Content is checked under the algorithm its claimed digest names.
	rec = nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/t1/web/blobs/uploads/?digest="+digestOf([]byte("other")), layer))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "DIGEST_INVALID")
	rec = nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/t1/web/blobs/uploads/?digest=sha384:"+strings.Repeat("a", 96), layer))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "DIGEST_INVALID")

	manifest := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",`+
		`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},`+
		`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":%d}]}`,
		digestOf(config), len(config), digestOf(layer), len(layer)))
	ref := digestOf(manifest)
	req := nodeRequest(t, http.MethodPut, "/v2/t1/web/manifests/"+ref, manifest)
	req.Header.Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
	rec = nodeServe(h, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Equal(t, ref, rec.Header().Get("Docker-Content-Digest"))

	for _, method := range []string{http.MethodHead, http.MethodGet} {
		rec = nodeServe(h, nodeRequest(t, method, "/v2/t1/web/manifests/"+ref, nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, ref, rec.Header().Get("Docker-Content-Digest"), method)
	}
	require.Equal(t, manifest, rec.Body.Bytes())

	rec = nodeServe(h, nodeRequest(t, http.MethodGet, "/v2/t1/web/referrers/"+ref, nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = nodeServe(h, nodeRequest(t, http.MethodGet, "/v2/t1/web/referrers/sha384:"+strings.Repeat("a", 96), nil))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

// TestNodeRegistryHandler_UploadsStreamPastTheInFlightCap checks that blob
// uploads stream to object storage rather than being held in memory: with
// an in-flight cap smaller than the blob, a chunked and a monolithic upload
// are stored and served, and no staged chunk outlives its upload, whether
// it committed, was refused or was cancelled.
func TestNodeRegistryHandler_UploadsStreamPastTheInFlightCap(t *testing.T) {
	objects := newWireObjects(t)
	h, err := distribution.NewNodeRegistryHandler(distribution.NodeRegistryConfig{
		Objects:         objects,
		TrustDomain:     "example.org",
		AllowUnattested: true,
		Limits:          distribution.OCIDistLimits{MaxChunkBytes: 512, MaxInFlightBytes: 1024},
	})
	require.NoError(t, err)
	digestOf := func(b []byte) string {
		sum := sha256.Sum256(b)
		return "sha256:" + hex.EncodeToString(sum[:])
	}
	blob := func(seed string) []byte {
		return bytes.Repeat([]byte(seed), 2000/len(seed)+1)[:2000]
	}

	// Chunked: four PATCHes, 2000 bytes in all, then the committing PUT.
	chunked := blob("chunked layer ")
	start := func() string {
		rec := nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/t1/web/blobs/uploads/", nil))
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		return rec.Header().Get("Location")
	}
	patch := func(loc string, from int, chunk []byte) {
		req := nodeRequest(t, http.MethodPatch, loc, chunk)
		req.Header.Set("Content-Range", fmt.Sprintf("%d-%d", from, from+len(chunk)-1))
		rec := nodeServe(h, req)
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		require.Equal(t, fmt.Sprintf("0-%d", from+len(chunk)-1), rec.Header().Get("Range"))
	}
	loc := start()
	for from := 0; from < len(chunked); from += 512 {
		patch(loc, from, chunked[from:min(from+512, len(chunked))])
	}
	rec := nodeServe(h, nodeRequest(t, http.MethodPut, loc+"?digest="+digestOf(chunked), nil))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// Monolithic: the whole blob in the POST body.
	whole := blob("monolithic layer ")
	rec = nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/t1/web/blobs/uploads/?digest="+digestOf(whole), whole))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// Serving a blob holds it in memory under the same cap, so the bytes
	// are read back through a handler on the same storage without it.
	reader, err := distribution.NewNodeRegistryHandler(distribution.NodeRegistryConfig{
		Objects:         objects,
		TrustDomain:     "example.org",
		AllowUnattested: true,
	})
	require.NoError(t, err)
	for _, b := range [][]byte{chunked, whole} {
		rec = nodeServe(reader, nodeRequest(t, http.MethodGet, "/v2/t1/web/blobs/"+digestOf(b), nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, b, rec.Body.Bytes())
	}

	// A commit whose digest is not the content's is refused, a cancelled
	// upload is gone, and a monolithic body that does not match is refused.
	loc = start()
	patch(loc, 0, chunked[:512])
	rec = nodeServe(h, nodeRequest(t, http.MethodPut, loc+"?digest="+digestOf(whole), nil))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "DIGEST_INVALID")
	loc = start()
	patch(loc, 0, chunked[:512])
	rec = nodeServe(h, nodeRequest(t, http.MethodDelete, loc, nil))
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	rec = nodeServe(h, nodeRequest(t, http.MethodPost, "/v2/t1/web/blobs/uploads/?digest="+digestOf(chunked), whole))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "DIGEST_INVALID")

	client, err := ociregistry.NewObjectStoreClient(objects)
	require.NoError(t, err)
	parts, _, _, err := client.List(context.Background(), "registry_upload_part", "", 100, "")
	require.NoError(t, err)
	require.Empty(t, parts, "staged chunks outlived their uploads")
}

func TestNodeRegistryHandler_RefusesMissingConfig(t *testing.T) {
	_, err := distribution.NewNodeRegistryHandler(distribution.NodeRegistryConfig{TrustDomain: "example.org"})
	require.Error(t, err)
	_, err = distribution.NewNodeRegistryHandler(distribution.NodeRegistryConfig{Objects: newWireObjects(t)})
	require.Error(t, err)
}
