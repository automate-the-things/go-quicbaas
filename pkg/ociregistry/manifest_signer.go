// Copyright (c) 2025 Jeremy Hahn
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
	"encoding/json"
	"time"
)

// defaultSigningKeyID is the signing key a push uses when it names none,
// the same default the encryption path uses for its key. The registry does
// not create it: until an operator creates an ECDSA P-256 or P-384 key of
// this ID in the KMS, such a push is refused with SigningKeyUnavailableError.
const defaultSigningKeyID = "registry-default"

// SigningKMSClient is the signing half of the registry's KMS seam, beside
// KMSClient: Sign signs a SHA-256 digest with keyID's asymmetric key and
// names the signature algorithm. The private key never leaves the KMS, and
// a missing key is an error: the signer never creates one. SDKSigner
// implements it on the SDK KMS (Security().KMS() plus Security().Crypto()).
type SigningKMSClient interface {
	Sign(ctx context.Context, keyID string, digest []byte) (signature []byte, algorithm string, err error)
}

// manifestSigningPayload is the byte string a manifest signature covers:
// the manifest JSON bound to the repository ref names, without the
// signature annotations and without the storage timestamps, so a verifier
// can rebuild it from the stored manifest. Only the repository is bound,
// not the tag or digest ref was pushed or pulled by: a push by tag
// publishes the same signed manifest under its digest, and a pull by
// either reference must verify it. The manifest content (config, layers,
// annotations) is in the payload itself, so the signature still binds it.
func manifestSigningPayload(ref string, m *ImageManifest) ([]byte, error) {
	repository, _ := splitPushRef(ref)
	unsigned := *m
	unsigned.Reference = repository
	unsigned.Annotations = withoutSignatureAnnotations(m.Annotations)
	unsigned.CreatedAt = time.Time{}
	unsigned.UpdatedAt = time.Time{}
	// The content digest and size describe the encoded body, which
	// carries the signature itself; publication sets them after signing.
	unsigned.ContentDigest = ""
	unsigned.ContentSize = 0
	return json.Marshal(&unsigned)
}

// withoutSignatureAnnotations returns a copy of annotations with every
// signature annotation removed; nil when nothing remains.
func withoutSignatureAnnotations(annotations map[string]string) map[string]string {
	out := make(map[string]string, len(annotations))
	for k, v := range annotations {
		if _, isSignature := signatureAnnotations[k]; !isSignature {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
