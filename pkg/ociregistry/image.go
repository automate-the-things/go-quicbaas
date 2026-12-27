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

// Layer represents a container image layer. The registry stores and serves
// its content as pushed: it encrypts no layer itself (the object store's
// tenant DEK protects blobs at rest), and a layer in the ocicrypt
// encrypted-layer format passes through as an opaque blob.
type Layer struct {
	// Digest is the content-addressable digest of the layer.
	Digest string `json:"digest"`

	// MediaType is the MIME type of the layer.
	MediaType string `json:"media_type"`

	// Size is the size of the layer in bytes.
	Size int64 `json:"size"`

	// Content is the layer content (compressed tar). It is part of the
	// JSON push and pull envelope the gRPC and REST transports carry, so a
	// pushed layer's bytes reach storage and come back on pull.
	Content []byte `json:"content,omitempty"`
}

// Image represents a container image.
type Image struct {
	// Manifest is the image manifest.
	Manifest *ImageManifest `json:"manifest"`

	// Config is the image configuration.
	Config []byte `json:"config,omitempty"`

	// Layers are the image layers.
	Layers []Layer `json:"layers"`
}
