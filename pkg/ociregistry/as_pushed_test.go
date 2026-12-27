// Copyright (c) 2025 Automate The Things, LLC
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

package ociregistry

import (
	"bytes"
	"context"
	"maps"
	"strconv"
	"testing"
)

// The ocicrypt encrypted-layer media type and its key annotations: the
// registry passes them through as opaque metadata.
const (
	ocicryptLayerType = "application/vnd.oci.image.layer.v1.tar+gzip+encrypted"
	ocicryptKeysJWE   = "org.opencontainers.image.enc.keys.jwe"
	ocicryptPubOpts   = "org.opencontainers.image.enc.pubopts"
)

// asPushedRegistry is a registry in the default configuration over an
// in-memory object store, with no KMS: the registry encrypts no layer itself
// (the object store's tenant DEK protects blobs at rest).
func asPushedRegistry(t *testing.T) (*Registry, *QuicBaaSStorage) {
	t.Helper()
	storage, err := NewQuicBaaSStorage(newMockStorageClient())
	if err != nil {
		t.Fatalf("NewQuicBaaSStorage: %v", err)
	}
	cfg := DefaultRegistryConfig()
	cfg.TLS.Enabled = false
	reg, err := NewRegistry(cfg, testLogger(), WithStorage(storage))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close() })
	return reg, storage
}

// TestOCIDistBackend_DefaultConfigStoresBytesAsPushed checks that the
// default registry, with no KMS, accepts a /v2/ push of an ocicrypt image and
// stores and serves every blob and the manifest as the exact bytes pushed,
// under their own digests.
func TestOCIDistBackend_DefaultConfigStoresBytesAsPushed(t *testing.T) {
	ctx := context.Background()
	reg, storage := asPushedRegistry(t)

	layer := []byte("\x00ocicrypt ciphertext the registry never opens\xff")
	layerDigest := sha256Digest(layer)
	config := []byte(`{"architecture":"amd64","os":"linux"}`)
	configDigest := sha256Digest(config)
	const mediaType = "application/vnd.oci.image.manifest.v1+json"
	// Key order and spacing that re-encoding would not keep.
	manifest := []byte(`{ "schemaVersion": 2, "mediaType": "` + mediaType + `",` +
		` "layers": [ { "mediaType": "` + ocicryptLayerType + `", "digest": "` + layerDigest + `", "size": ` + strconv.Itoa(len(layer)) +
		`, "annotations": { "` + ocicryptKeysJWE + `": "d3JhcHBlZA==", "` + ocicryptPubOpts + `": "e30=" } } ],` +
		` "config": { "mediaType": "application/vnd.oci.image.config.v1+json", "digest": "` + configDigest + `", "size": ` + strconv.Itoa(len(config)) + ` } }`)

	for _, b := range [][]byte{layer, config} {
		if err := reg.PutBlob(ctx, "secure/app", sha256Digest(b), b); err != nil {
			t.Fatalf("PutBlob with the default config: %v", err)
		}
	}
	manifestDigest, err := reg.PutManifest(ctx, "secure/app", "v1", mediaType, manifest)
	if err != nil {
		t.Fatalf("PutManifest with the default config: %v", err)
	}
	if manifestDigest != sha256Digest(manifest) {
		t.Fatalf("PutManifest digest = %s, want the digest of the pushed bytes %s", manifestDigest, sha256Digest(manifest))
	}

	// The object store holds each pushed body unchanged under its digest.
	for _, b := range [][]byte{layer, config, manifest} {
		stored, err := storage.GetBlob(ctx, sha256Digest(b))
		if err != nil || !bytes.Equal(stored, b) {
			t.Fatalf("object store at %s = %q, %v; want the pushed bytes", sha256Digest(b), stored, err)
		}
	}

	// The distribution API serves them back unchanged.
	got, err := reg.GetBlob(ctx, "secure/app", layerDigest)
	if err != nil || !bytes.Equal(got, layer) {
		t.Fatalf("GetBlob = %q, %v; want the pushed layer", got, err)
	}
	if size, err := reg.BlobSize(ctx, "secure/app", layerDigest); err != nil || size != int64(len(layer)) {
		t.Fatalf("BlobSize = %d, %v; want %d", size, err, len(layer))
	}
	for _, ref := range []string{"v1", manifestDigest} {
		gotType, body, err := reg.GetManifest(ctx, "secure/app", ref)
		if err != nil || gotType != mediaType || !bytes.Equal(body, manifest) {
			t.Fatalf("GetManifest(%s) = %s, %q, %v; want the pushed manifest", ref, gotType, body, err)
		}
	}
}

// TestRegistryPush_DefaultConfigKeepsLayersAsPushed checks that Push in the
// default configuration, with no KMS, stores an ocicrypt layer as given and
// adds no annotation to the manifest or its layer descriptors.
func TestRegistryPush_DefaultConfigKeepsLayersAsPushed(t *testing.T) {
	ctx := context.Background()
	reg, storage := asPushedRegistry(t)

	img := digestImage("\x00ocicrypt layer ciphertext\xff", `{"os":"linux"}`)
	img.Layers[0].MediaType = ocicryptLayerType
	img.Manifest.Layers[0].MediaType = ocicryptLayerType
	layerAnn := map[string]string{ocicryptKeysJWE: "d3JhcHBlZA==", ocicryptPubOpts: "e30="}
	img.Manifest.Layers[0].Annotations = maps.Clone(layerAnn)
	img.Manifest.Annotations = map[string]string{"org.opencontainers.image.title": "app"}
	content := bytes.Clone(img.Layers[0].Content)
	digest := img.Layers[0].Digest

	if err := reg.Push(ctx, "secure/app:v1", img, PushOptions{}); err != nil {
		t.Fatalf("Push with the default config: %v", err)
	}
	if stored, err := storage.GetBlob(ctx, digest); err != nil || !bytes.Equal(stored, content) {
		t.Fatalf("object store at %s = %q, %v; want the pushed layer", digest, stored, err)
	}

	pulled, err := reg.Pull(ctx, "secure/app:v1", PullOptions{})
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if len(pulled.Layers) != 1 || !bytes.Equal(pulled.Layers[0].Content, content) || pulled.Layers[0].MediaType != ocicryptLayerType {
		t.Fatalf("pulled layers = %+v; want the pushed ocicrypt layer", pulled.Layers)
	}
	if got := pulled.Manifest.Layers[0].Annotations; !maps.Equal(got, layerAnn) {
		t.Fatalf("layer annotations = %v; want exactly the pushed %v", got, layerAnn)
	}
	if got := pulled.Manifest.Annotations; !maps.Equal(got, map[string]string{"org.opencontainers.image.title": "app"}) {
		t.Fatalf("manifest annotations = %v; want exactly the pushed ones", got)
	}
}
