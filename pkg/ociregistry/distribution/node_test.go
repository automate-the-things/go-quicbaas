package distribution_test

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestNodeRegistryHandler_RefusesMissingConfig(t *testing.T) {
	_, err := distribution.NewNodeRegistryHandler(distribution.NodeRegistryConfig{TrustDomain: "example.org"})
	require.Error(t, err)
	_, err = distribution.NewNodeRegistryHandler(distribution.NodeRegistryConfig{Objects: newWireObjects(t)})
	require.Error(t, err)
}
