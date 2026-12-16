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
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
)

const (
	plainLayerType   = "application/vnd.oci.image.layer.v1.tar+gzip"
	ociManifestType  = "application/vnd.oci.image.manifest.v1+json"
	ociIndexType     = "application/vnd.oci.image.index.v1+json"
	ociConfigType    = "application/vnd.oci.image.config.v1+json"
	encryptedRepo    = "secure/app"
	encryptedLayerV1 = "\x00ocicrypt ciphertext\xff"
)

// encryptedLayersRegistry is a registry over an in-memory object store with
// RequireEncryptedLayers set as given.
func encryptedLayersRegistry(t *testing.T, require bool) *Registry {
	t.Helper()
	storage, err := NewQuicBaaSStorage(newMockStorageClient())
	if err != nil {
		t.Fatalf("NewQuicBaaSStorage: %v", err)
	}
	cfg := DefaultRegistryConfig()
	cfg.TLS.Enabled = false
	cfg.RequireEncryptedLayers = require
	reg, err := NewRegistry(cfg, testLogger(), WithStorage(storage))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close() })
	return reg
}

// putLayerManifest pushes one layer and a config into encryptedRepo and then
// a manifest listing that layer with layerType, returning PutManifest's
// result.
func putLayerManifest(t *testing.T, reg *Registry, layerType string) (string, error) {
	t.Helper()
	ctx := context.Background()
	layer := []byte(encryptedLayerV1 + layerType)
	config := []byte(`{"architecture":"amd64","os":"linux"}`)
	for _, b := range [][]byte{layer, config} {
		if err := reg.PutBlob(ctx, encryptedRepo, sha256Digest(b), b); err != nil {
			t.Fatalf("PutBlob: %v", err)
		}
	}
	manifest := []byte(`{"schemaVersion":2,"mediaType":"` + ociManifestType + `",` +
		`"config":{"mediaType":"` + ociConfigType + `","digest":"` + sha256Digest(config) + `","size":` + strconv.Itoa(len(config)) + `},` +
		`"layers":[{"mediaType":"` + layerType + `","digest":"` + sha256Digest(layer) + `","size":` + strconv.Itoa(len(layer)) + `}]}`)
	return reg.PutManifest(ctx, encryptedRepo, "v1", ociManifestType, manifest)
}

func TestIsEncryptedLayerMediaType(t *testing.T) {
	for mediaType, want := range map[string]bool{
		"application/vnd.oci.image.layer.v1.tar+encrypted":             true,
		"application/vnd.oci.image.layer.v1.tar+gzip+encrypted":        true,
		"application/vnd.oci.image.layer.v1.tar+zstd+encrypted":        true,
		"application/vnd.docker.image.rootfs.diff.tar.gzip+encrypted":  true,
		"application/vnd.oci.image.layer.v1.tar":                       false,
		plainLayerType:                                                 false,
		"application/vnd.oci.image.layer.v1.tar+encrypted+gzip":        false,
		"application/vnd.oci.image.layer.nondistributable.v1.tar+gzip": false,
		"": false,
	} {
		if got := IsEncryptedLayerMediaType(mediaType); got != want {
			t.Errorf("IsEncryptedLayerMediaType(%q) = %v, want %v", mediaType, got, want)
		}
	}
}

// TestPutManifest_AcceptsUnencryptedLayersByDefault checks that a registry
// in the default configuration stores a manifest listing a plain layer.
func TestPutManifest_AcceptsUnencryptedLayersByDefault(t *testing.T) {
	if DefaultRegistryConfig().RequireEncryptedLayers {
		t.Fatal("RequireEncryptedLayers is on by default; want off")
	}
	if _, err := putLayerManifest(t, encryptedLayersRegistry(t, false), plainLayerType); err != nil {
		t.Fatalf("PutManifest of a plain layer by default: %v", err)
	}
}

// TestPutManifest_RequireEncryptedLayersRefusesAPlainLayer checks that with
// RequireEncryptedLayers a manifest listing a plain layer is refused as an
// invalid manifest naming the layer, and nothing is stored under the tag.
func TestPutManifest_RequireEncryptedLayersRefusesAPlainLayer(t *testing.T) {
	reg := encryptedLayersRegistry(t, true)
	_, err := putLayerManifest(t, reg, plainLayerType)
	var invalid InvalidManifestError
	if !errors.As(err, &invalid) {
		t.Fatalf("PutManifest of a plain layer = %v; want InvalidManifestError", err)
	}
	if !strings.Contains(invalid.Reason, plainLayerType) || !strings.Contains(invalid.Reason, "requires encrypted layers") {
		t.Fatalf("refusal reason = %q; want it to name the media type and the requirement", invalid.Reason)
	}
	if _, _, err := reg.GetManifest(context.Background(), encryptedRepo, "v1"); err == nil {
		t.Fatal("the refused manifest is served under its tag")
	}
}

// TestPutManifest_RequireEncryptedLayersAcceptsEncryptedLayers checks that
// with RequireEncryptedLayers a manifest whose layers are all in the
// ocicrypt encrypted-layer format is stored.
func TestPutManifest_RequireEncryptedLayersAcceptsEncryptedLayers(t *testing.T) {
	if _, err := putLayerManifest(t, encryptedLayersRegistry(t, true), ocicryptLayerType); err != nil {
		t.Fatalf("PutManifest of an encrypted layer: %v", err)
	}
}

// TestPutManifest_RequireEncryptedLayersAcceptsAnIndex checks that an index,
// which lists manifests and no layers, is not refused by the setting.
func TestPutManifest_RequireEncryptedLayersAcceptsAnIndex(t *testing.T) {
	ctx := context.Background()
	reg := encryptedLayersRegistry(t, true)
	digest, err := putLayerManifest(t, reg, ocicryptLayerType)
	if err != nil {
		t.Fatalf("PutManifest of an encrypted layer: %v", err)
	}
	_, body, err := reg.GetManifest(ctx, encryptedRepo, digest)
	if err != nil {
		t.Fatalf("GetManifest: %v", err)
	}
	index := []byte(`{"schemaVersion":2,"mediaType":"` + ociIndexType + `",` +
		`"manifests":[{"mediaType":"` + ociManifestType + `","digest":"` + digest + `","size":` + strconv.Itoa(len(body)) + `}]}`)
	if _, err := reg.PutManifest(ctx, encryptedRepo, "multi", ociIndexType, index); err != nil {
		t.Fatalf("PutManifest of an index: %v", err)
	}
}

// TestRegistryPush_RequireEncryptedLayers checks that Push applies the same
// setting: a plain layer is refused and an ocicrypt layer is stored.
func TestRegistryPush_RequireEncryptedLayers(t *testing.T) {
	ctx := context.Background()
	reg := encryptedLayersRegistry(t, true)

	plain := digestImage("plain layer", `{"os":"linux"}`)
	plain.Layers[0].MediaType = plainLayerType
	plain.Manifest.Layers[0].MediaType = plainLayerType
	if err := reg.Push(ctx, "secure/app:plain", plain, PushOptions{}); !errors.As(err, &InvalidManifestError{}) {
		t.Fatalf("Push of a plain layer = %v; want InvalidManifestError", err)
	}

	encrypted := digestImage(encryptedLayerV1, `{"os":"linux"}`)
	encrypted.Layers[0].MediaType = ocicryptLayerType
	encrypted.Manifest.Layers[0].MediaType = ocicryptLayerType
	if err := reg.Push(ctx, "secure/app:enc", encrypted, PushOptions{}); err != nil {
		t.Fatalf("Push of an ocicrypt layer: %v", err)
	}
}
