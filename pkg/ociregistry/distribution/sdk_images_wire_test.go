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

package distribution_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry/distribution"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/images"
)

// wireDescriptor is a content descriptor in a test manifest.
type wireDescriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int    `json:"size"`
}

// wireManifest is an OCI image manifest built by the test.
type wireManifest struct {
	SchemaVersion int              `json:"schemaVersion"`
	MediaType     string           `json:"mediaType"`
	ArtifactType  string           `json:"artifactType,omitempty"`
	Config        wireDescriptor   `json:"config"`
	Layers        []wireDescriptor `json:"layers"`
	Subject       *wireDescriptor  `json:"subject,omitempty"`
}

func wireRegistry(t *testing.T) http.Handler {
	t.Helper()
	h, _ := wireRegistryAndBackend(t)
	return h
}

// wireRegistryAndBackend returns the wire handler and the registry behind
// it, so a test can push through Registry.Push and pull through /v2/.
func wireRegistryAndBackend(t *testing.T) (http.Handler, *ociregistry.Registry) {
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
	})
	require.NoError(t, err)
	return h, reg
}

// wireAttestor is a no-op attestor: attestation is off on the wire registry.
type wireAttestor struct{}

func (wireAttestor) VerifyQuote(context.Context, []byte, []byte, []byte, []byte) (map[int][]byte, error) {
	return map[int][]byte{}, nil
}

func (wireAttestor) GenerateNonce(context.Context) ([]byte, error) {
	return []byte("wire-nonce"), nil
}

// wirePolicy allows every request.
type wirePolicy struct{}

func (wirePolicy) Evaluate(context.Context, string, map[string]any) (*ociregistry.PolicyDecision, error) {
	return &ociregistry.PolicyDecision{Allow: true}, nil
}

// wireSessions is an in-memory session store.
type wireSessions struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (s *wireSessions) Put(_ context.Context, entityType, key string, value []byte, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = make(map[string][]byte)
	}
	s.m[entityType+"/"+key] = append([]byte(nil), value...)
	return nil
}

func (s *wireSessions) Get(_ context.Context, entityType, key string) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[entityType+"/"+key]
	return v, ok, nil
}

func (s *wireSessions) Delete(_ context.Context, entityType, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, entityType+"/"+key)
	return nil
}

// TestSDKImagesWire pushes and pulls an image and a referrer through the
// real /v2/ handler with the SDK image client.
func TestSDKImagesWire(t *testing.T) {
	srv := httptest.NewServer(wireRegistry(t))
	t.Cleanup(srv.Close)
	c, err := images.NewClient(srv.URL, images.WithHTTPClient(srv.Client()))
	require.NoError(t, err)
	ctx := context.Background()
	const repo = "team/app"

	require.NoError(t, c.Ping(ctx))

	configBlob := []byte(`{"architecture":"amd64","os":"linux"}`)
	layerBlob := []byte("layer contents for the wire test")
	configDigest, err := c.PushBlob(ctx, repo, configBlob)
	require.NoError(t, err)
	layerDigest, err := c.PushBlob(ctx, repo, layerBlob)
	require.NoError(t, err)
	ok, err := c.BlobExists(ctx, repo, layerDigest)
	require.NoError(t, err)
	require.True(t, ok)

	image, err := json.Marshal(wireManifest{
		SchemaVersion: 2,
		MediaType:     images.MediaTypeOCIManifest,
		Config:        wireDescriptor{MediaType: "application/vnd.oci.image.config.v1+json", Digest: configDigest, Size: len(configBlob)},
		Layers:        []wireDescriptor{{MediaType: "application/vnd.oci.image.layer.v1.tar", Digest: layerDigest, Size: len(layerBlob)}},
	})
	require.NoError(t, err)
	pushed, err := c.PutManifest(ctx, repo, "v1", images.MediaTypeOCIManifest, image)
	require.NoError(t, err)
	require.NotEmpty(t, pushed.Digest)
	require.Empty(t, pushed.Subject)

	byTag, err := c.GetManifest(ctx, repo, "v1")
	require.NoError(t, err)
	byDigest, err := c.GetManifest(ctx, repo, pushed.Digest)
	require.NoError(t, err)
	require.Equal(t, image, byTag.Body)
	require.Equal(t, byTag.Body, byDigest.Body)
	require.Equal(t, images.MediaTypeOCIManifest, byTag.MediaType)
	require.Equal(t, byTag.MediaType, byDigest.MediaType)
	require.Equal(t, pushed.Digest, byTag.Digest)

	tags, err := c.Tags(ctx, repo)
	require.NoError(t, err)
	require.Contains(t, tags, "v1")
	repos, err := c.Catalog(ctx)
	require.NoError(t, err)
	require.Contains(t, repos, repo)

	const sigType = "application/vnd.example.signature.v1+json"
	referrer, err := json.Marshal(wireManifest{
		SchemaVersion: 2,
		MediaType:     images.MediaTypeOCIManifest,
		ArtifactType:  sigType,
		Config:        wireDescriptor{MediaType: "application/vnd.oci.empty.v1+json", Digest: configDigest, Size: len(configBlob)},
		Layers:        []wireDescriptor{{MediaType: "application/octet-stream", Digest: layerDigest, Size: len(layerBlob)}},
		Subject:       &wireDescriptor{MediaType: images.MediaTypeOCIManifest, Digest: pushed.Digest, Size: len(image)},
	})
	require.NoError(t, err)
	sig, err := c.PutManifest(ctx, repo, "sig", images.MediaTypeOCIManifest, referrer)
	require.NoError(t, err)
	require.Equal(t, pushed.Digest, sig.Subject)

	list, err := c.Referrers(ctx, repo, pushed.Digest, "")
	require.NoError(t, err)
	require.False(t, list.FiltersApplied)
	require.True(t, hasReferrer(list.Descriptors, sig.Digest), "referrers %+v", list.Descriptors)
	filtered, err := c.Referrers(ctx, repo, pushed.Digest, sigType)
	require.NoError(t, err)
	require.True(t, filtered.FiltersApplied)
	require.True(t, hasReferrer(filtered.Descriptors, sig.Digest), "referrers %+v", filtered.Descriptors)

	require.NoError(t, c.DeleteManifest(ctx, repo, sig.Digest))

	got, err := c.GetBlob(ctx, repo, layerDigest)
	require.NoError(t, err)
	require.Equal(t, layerBlob, got)
}

// TestSDKImagesWireRefusesNonManifestJSON pushes, through the image SDK
// and the real registry backend, JSON that is not an OCI manifest: each
// is a 400 MANIFEST_INVALID, while a valid manifest and an index of it
// are accepted.
func TestSDKImagesWireRefusesNonManifestJSON(t *testing.T) {
	srv := httptest.NewServer(wireRegistry(t))
	t.Cleanup(srv.Close)
	c, err := images.NewClient(srv.URL, images.WithHTTPClient(srv.Client()))
	require.NoError(t, err)
	ctx := context.Background()
	const repo = "team/app"

	configBlob := []byte(`{"architecture":"amd64","os":"linux"}`)
	configDigest, err := c.PushBlob(ctx, repo, configBlob)
	require.NoError(t, err)
	config := wireDescriptor{MediaType: "application/vnd.oci.image.config.v1+json", Digest: configDigest, Size: len(configBlob)}

	schemaV1, err := json.Marshal(wireManifest{SchemaVersion: 1, MediaType: images.MediaTypeOCIManifest, Config: config, Layers: []wireDescriptor{}})
	require.NoError(t, err)
	badLayer, err := json.Marshal(wireManifest{
		SchemaVersion: 2,
		MediaType:     images.MediaTypeOCIManifest,
		Config:        config,
		Layers:        []wireDescriptor{{MediaType: "application/vnd.oci.image.layer.v1.tar", Digest: "sha256:zz", Size: 1}},
	})
	require.NoError(t, err)
	for name, body := range map[string][]byte{
		"null":             []byte(`null`),
		"empty object":     []byte(`{}`),
		"schemaVersion 1":  schemaV1,
		"bad layer digest": badLayer,
	} {
		_, err := c.PutManifest(ctx, repo, "bad", images.MediaTypeOCIManifest, body)
		var regErr *images.RegistryError
		require.ErrorAs(t, err, &regErr, name)
		require.Equal(t, http.StatusBadRequest, regErr.Status, name)
		require.Equal(t, "MANIFEST_INVALID", regErr.Code, name)
	}
	_, err = c.GetManifest(ctx, repo, "bad")
	require.Error(t, err, "a refused manifest was stored")

	image, err := json.Marshal(wireManifest{SchemaVersion: 2, MediaType: images.MediaTypeOCIManifest, Config: config, Layers: []wireDescriptor{}})
	require.NoError(t, err)
	pushed, err := c.PutManifest(ctx, repo, "v1", images.MediaTypeOCIManifest, image)
	require.NoError(t, err)
	index := []byte(`{"schemaVersion":2,"mediaType":"` + images.MediaTypeOCIIndex + `","manifests":[` +
		`{"mediaType":"` + images.MediaTypeOCIManifest + `","digest":"` + pushed.Digest + `","size":` + strconv.Itoa(len(image)) + `}]}`)
	_, err = c.PutManifest(ctx, repo, "multi", images.MediaTypeOCIIndex, index)
	require.NoError(t, err)
	got, err := c.GetManifest(ctx, repo, "multi")
	require.NoError(t, err)
	require.Equal(t, index, got.Body)
}

func hasReferrer(ds []images.Descriptor, digest string) bool {
	for _, d := range ds {
		if d.Digest == digest {
			return true
		}
	}
	return false
}

// A registry that fails a blob lookup does not tell the SDK the blob is
// absent: BlobExists returns the error, and a 404 is still false.
func TestSDKImagesWire_BlobExistsServerErrorIsAnError(t *testing.T) {
	backendFails := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if backendFails {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	c, err := images.NewClient(srv.URL, images.WithHTTPClient(srv.Client()))
	require.NoError(t, err)
	digest := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	exists, err := c.BlobExists(context.Background(), "apps/web", digest)
	require.NoError(t, err)
	require.False(t, exists)

	backendFails = true
	exists, err = c.BlobExists(context.Background(), "apps/web", digest)
	require.Error(t, err)
	require.False(t, exists)
}
