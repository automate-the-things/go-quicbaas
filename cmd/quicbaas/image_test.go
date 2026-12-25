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

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry/distribution"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/images"
)

// imageTestDescriptor is a content descriptor in a test manifest.
type imageTestDescriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int    `json:"size"`
}

// imageTestManifest is an OCI image manifest for the tests.
type imageTestManifest struct {
	SchemaVersion int                   `json:"schemaVersion"`
	MediaType     string                `json:"mediaType"`
	ArtifactType  string                `json:"artifactType,omitempty"`
	Config        imageTestDescriptor   `json:"config"`
	Layers        []imageTestDescriptor `json:"layers"`
	Subject       *imageTestDescriptor  `json:"subject,omitempty"`
}

// imageTestAttestor accepts every quote.
type imageTestAttestor struct{}

func (imageTestAttestor) VerifyQuote(context.Context, []byte, []byte, []byte, []byte) (map[int][]byte, error) {
	return map[int][]byte{}, nil
}

func (imageTestAttestor) GenerateNonce(context.Context) ([]byte, error) {
	return []byte("image-cli-nonce"), nil
}

// imageTestPolicy allows every request.
type imageTestPolicy struct{}

func (imageTestPolicy) Evaluate(context.Context, string, map[string]any) (*ociregistry.PolicyDecision, error) {
	return &ociregistry.PolicyDecision{Allow: true}, nil
}

// imageTestSessions is an in-memory session store.
type imageTestSessions struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (s *imageTestSessions) Put(_ context.Context, entityType, key string, value []byte, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = make(map[string][]byte)
	}
	s.m[entityType+"/"+key] = append([]byte(nil), value...)
	return nil
}

func (s *imageTestSessions) Get(_ context.Context, entityType, key string) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[entityType+"/"+key]
	return v, ok, nil
}

func (s *imageTestSessions) Delete(_ context.Context, entityType, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, entityType+"/"+key)
	return nil
}

// newImageTestStorage is registry storage over the object-storage service
// with one memory backend.
func newImageTestStorage(t *testing.T) *ociregistry.QuicBaaSStorage {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "warn", Format: "json", Output: "stdout", Component: "ociregistry-cli"})
	require.NoError(t, err)
	logAdapter := logger.NewAdapter(log)

	catalogStorage, err := catalog.NewKVStorage(catalog.NewMemoryKV())
	require.NoError(t, err)
	catalogManager, err := catalog.NewCatalogManager(&catalog.ManagerConfig{Storage: catalogStorage, Logger: logAdapter})
	require.NoError(t, err)

	backendManager, err := catalog.NewBackendManager(catalog.DefaultBackendManagerConfig())
	require.NoError(t, err)
	require.NoError(t, backendManager.RegisterBackend("primary", &catalog.BackendConfig{
		Type: "memory", Enabled: true, Default: true, Tier: catalog.TierHot,
	}))
	resolver := config.NewObjectStoreResolver(&config.ObjectStoreFullConfig{
		Defaults: config.ObjectStoreDefaults{PrimaryBackend: "primary", Compression: "none"},
	}, nil)

	workerManager := catalog.NewWorkerManager(logAdapter)
	objects, err := service.NewObjectStorageService(catalogManager, backendManager, resolver, workerManager, logAdapter)
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, workerManager.Close())
		assert.NoError(t, backendManager.Close())
		assert.NoError(t, catalogManager.Close())
	})

	storage, err := ociregistry.NewObjectStorage(objects, nil)
	require.NoError(t, err)
	return storage
}

// withImageRegistry serves a real /v2/ handler, points the CLI's client
// factory at it and returns a counter of the requests the server saw.
func withImageRegistry(t *testing.T) *atomic.Int64 {
	t.Helper()
	storage := newImageTestStorage(t)
	cfg := ociregistry.DefaultRegistryConfig()
	cfg.TLS.Enabled = false
	cfg.Storage.Encrypted = false
	cfg.Encryption.EncryptByDefault = false
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	reg, err := ociregistry.NewRegistry(cfg, log, ociregistry.WithStorage(storage))
	require.NoError(t, err)
	t.Cleanup(func() { _ = reg.Close() })

	auth, err := ociregistry.NewRegistryAuthHandler(imageTestAttestor{}, imageTestPolicy{}, &imageTestSessions{})
	require.NoError(t, err)
	h, err := distribution.NewRegistryHandler(distribution.RegistryHandlerConfig{
		Logger:  log,
		Backend: reg,
		Identity: func(*http.Request) (string, bool) {
			return "spiffe://example.test/workload/image-cli", true
		},
		Auth:        auth,
		Attestation: &ociregistry.RegistryAttestationConfig{RequireAttestation: false},
	})
	require.NoError(t, err)

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	origFactory, origTimeout := imagesClientFactory, globalTimeout
	imagesClientFactory = func() (*quicbaas.ImagesClient, error) {
		return images.NewClient(srv.URL, images.WithHTTPClient(srv.Client()))
	}
	globalTimeout = 30 * time.Second
	t.Cleanup(func() { imagesClientFactory, globalTimeout = origFactory, origTimeout })
	return &hits
}

func runImageCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newImageCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func imageSHA(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// pushImageBlobs pushes a config and a layer blob through the CLI and
// returns them.
func pushImageBlobs(t *testing.T, dir, repo string) (configBlob, layerBlob []byte) {
	t.Helper()
	configBlob = []byte(`{"architecture":"amd64","os":"linux"}`)
	layerBlob = []byte("layer contents for the image CLI test")
	for name, blob := range map[string][]byte{"config.json": configBlob, "layer.tar": layerBlob} {
		out, err := runImageCLI(t, "blob", "push", repo, "--file", writeFixture(t, dir, name, blob))
		require.NoError(t, err, out)
		require.Contains(t, out, imageSHA(blob))
	}
	return configBlob, layerBlob
}

func imageManifest(t *testing.T, configBlob, layerBlob []byte, artifactType string, subject *imageTestDescriptor) []byte {
	t.Helper()
	body, err := json.Marshal(imageTestManifest{
		SchemaVersion: 2,
		MediaType:     images.MediaTypeOCIManifest,
		ArtifactType:  artifactType,
		Config:        imageTestDescriptor{MediaType: "application/vnd.oci.image.config.v1+json", Digest: imageSHA(configBlob), Size: len(configBlob)},
		Layers:        []imageTestDescriptor{{MediaType: "application/vnd.oci.image.layer.v1.tar", Digest: imageSHA(layerBlob), Size: len(layerBlob)}},
		Subject:       subject,
	})
	require.NoError(t, err)
	return body
}

func TestImageCLIRoundTrip(t *testing.T) {
	withImageRegistry(t)
	dir := t.TempDir()
	const repo = "team/app"

	configBlob, layerBlob := pushImageBlobs(t, dir, repo)

	pulled := filepath.Join(dir, "pulled.tar")
	out, err := runImageCLI(t, "blob", "pull", repo, imageSHA(layerBlob), "--out", pulled)
	require.NoError(t, err, out)
	got, err := os.ReadFile(pulled)
	require.NoError(t, err)
	require.Equal(t, layerBlob, got)

	out, err = runImageCLI(t, "blob", "pull", repo, imageSHA(configBlob))
	require.NoError(t, err, out)
	require.Equal(t, string(configBlob), out)

	body := imageManifest(t, configBlob, layerBlob, "", nil)
	manifestFile := writeFixture(t, dir, "manifest.json", body)
	out, err = runImageCLI(t, "manifest", "put", repo, "v1", "--file", manifestFile, "--media-type", images.MediaTypeOCIManifest, "--output", "json")
	require.NoError(t, err, out)
	var pushed struct {
		Digest string `json:"digest"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &pushed), out)
	require.Equal(t, imageSHA(body), pushed.Digest)

	gotManifest := filepath.Join(dir, "got.json")
	out, err = runImageCLI(t, "manifest", "get", repo, "v1", "--out", gotManifest)
	require.NoError(t, err, out)
	require.Contains(t, out, imageSHA(body))
	require.Contains(t, out, images.MediaTypeOCIManifest)
	written, err := os.ReadFile(gotManifest)
	require.NoError(t, err)
	require.Equal(t, body, written)

	out, err = runImageCLI(t, "manifest", "get", repo, imageSHA(body))
	require.NoError(t, err, out)
	require.Equal(t, string(body), out)

	out, err = runImageCLI(t, "tags", repo)
	require.NoError(t, err, out)
	require.Contains(t, out, "v1")
	out, err = runImageCLI(t, "tags", repo, "--output", "yaml")
	require.NoError(t, err, out)
	require.Contains(t, out, "v1")

	out, err = runImageCLI(t, "catalog")
	require.NoError(t, err, out)
	require.Contains(t, out, repo)
	out, err = runImageCLI(t, "catalog", "--output", "json")
	require.NoError(t, err, out)
	var repos []string
	require.NoError(t, json.Unmarshal([]byte(out), &repos), out)
	require.Contains(t, repos, repo)
}

func TestImageCLIReferrers(t *testing.T) {
	withImageRegistry(t)
	dir := t.TempDir()
	const repo = "team/signed"
	const sigType = "application/vnd.example.signature.v1+json"

	configBlob, layerBlob := pushImageBlobs(t, dir, repo)
	image := imageManifest(t, configBlob, layerBlob, "", nil)
	out, err := runImageCLI(t, "manifest", "put", repo, "v1", "--file", writeFixture(t, dir, "image.json", image), "--media-type", images.MediaTypeOCIManifest)
	require.NoError(t, err, out)

	subject := &imageTestDescriptor{MediaType: images.MediaTypeOCIManifest, Digest: imageSHA(image), Size: len(image)}
	sig := imageManifest(t, configBlob, layerBlob, sigType, subject)
	out, err = runImageCLI(t, "manifest", "put", repo, "sig", "--file", writeFixture(t, dir, "sig.json", sig), "--media-type", images.MediaTypeOCIManifest)
	require.NoError(t, err, out)
	require.Contains(t, out, imageSHA(sig))
	require.Contains(t, out, imageSHA(image), "the subject the registry echoed")

	for _, args := range [][]string{
		{"referrers", repo, imageSHA(image), "--output", "json"},
		{"referrers", repo, imageSHA(image), "--artifact-type", sigType, "--output", "json"},
	} {
		out, err = runImageCLI(t, args...)
		require.NoError(t, err, out)
		var list struct {
			Descriptors    []images.Descriptor `json:"descriptors"`
			FiltersApplied bool                `json:"filtersApplied"`
		}
		require.NoError(t, json.Unmarshal([]byte(out), &list), out)
		require.Equal(t, len(args) == 7, list.FiltersApplied, args)
		found := false
		for _, d := range list.Descriptors {
			found = found || (d.Digest == imageSHA(sig) && d.ArtifactType == sigType)
		}
		require.True(t, found, "referrers %+v", list.Descriptors)
	}

	out, err = runImageCLI(t, "referrers", repo, imageSHA(image))
	require.NoError(t, err, out)
	require.Contains(t, out, imageSHA(sig))
	require.Contains(t, out, sigType)
}

func TestImageCLIManifestDelete(t *testing.T) {
	withImageRegistry(t)
	dir := t.TempDir()
	const repo = "team/gone"

	configBlob, layerBlob := pushImageBlobs(t, dir, repo)
	body := imageManifest(t, configBlob, layerBlob, "", nil)
	out, err := runImageCLI(t, "manifest", "put", repo, "v1", "--file", writeFixture(t, dir, "m.json", body), "--media-type", images.MediaTypeOCIManifest)
	require.NoError(t, err, out)

	out, err = runImageCLI(t, "manifest", "delete", repo, imageSHA(body))
	require.NoError(t, err, out)
	require.Contains(t, out, imageSHA(body))

	_, err = runImageCLI(t, "manifest", "get", repo, imageSHA(body))
	require.Error(t, err)
	var cmdErr *ImageCommandError
	require.True(t, errors.As(err, &cmdErr), "%T: %v", err, err)
	require.Equal(t, "manifest get", cmdErr.Op)
	require.NotNil(t, errors.Unwrap(err))
}

func TestImageCLIBadArgs(t *testing.T) {
	hits := withImageRegistry(t)
	dir := t.TempDir()
	file := writeFixture(t, dir, "blob", []byte("x"))

	for name, args := range map[string][]string{
		"tags without a name":     {"tags"},
		"tags with two names":     {"tags", "a", "b"},
		"catalog with an arg":     {"catalog", "x"},
		"blob push without file":  {"blob", "push", "team/app"},
		"blob push missing file":  {"blob", "push", "team/app", "--file", filepath.Join(dir, "nope")},
		"blob pull no digest":     {"blob", "pull", "team/app"},
		"blob pull bad digest":    {"blob", "pull", "team/app", "sha256:zz"},
		"manifest put no ref":     {"manifest", "put", "team/app", "--file", file, "--media-type", images.MediaTypeOCIManifest},
		"manifest put no type":    {"manifest", "put", "team/app", "v1", "--file", file},
		"manifest get extra":      {"manifest", "get", "team/app", "v1", "v2"},
		"manifest delete no ref":  {"manifest", "delete", "team/app"},
		"referrers bad digest":    {"referrers", "team/app", "not-a-digest"},
		"referrers no digest":     {"referrers", "team/app"},
		"unknown output":          {"catalog", "--output", "xml"},
		"referrers short digest":  {"referrers", "team/app", "sha256:abc"},
		"blob pull upper digest":  {"blob", "pull", "team/app", "sha256:" + strings.Repeat("A", 64)},
		"manifest get no ref arg": {"manifest", "get", "team/app"},
	} {
		_, err := runImageCLI(t, args...)
		require.Error(t, err, name)
	}
	require.Zero(t, hits.Load(), "a bad invocation reached the registry")

	_, err := runImageCLI(t, "blob", "pull", "team/app", "sha256:zz")
	var digestErr *InvalidImageDigestError
	require.True(t, errors.As(err, &digestErr), "%T: %v", err, err)
	require.NotEmpty(t, digestErr.Error())

	_, err = runImageCLI(t, "blob", "push", "team/app", "--file", filepath.Join(dir, "nope"))
	var fileErr *ImageFileError
	require.True(t, errors.As(err, &fileErr), "%T: %v", err, err)
	require.True(t, errors.Is(err, os.ErrNotExist))
	require.NotEmpty(t, fileErr.Error())

	imagesClientFactory = func() (*quicbaas.ImagesClient, error) { return nil, errors.New("no client") }
	_, err = runImageCLI(t, "catalog")
	require.Error(t, err)
}
