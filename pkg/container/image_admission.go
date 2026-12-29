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

package container

import (
	"context"
	"errors"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// Launch admission: default deny
// =============================================================================
//
// A measured launch runs only an image whose signature verifies and that
// carries software-factory provenance. The signature is ImageSignature on
// the spec; an ImageVerifier (the Verifier's, built on go-xkms) judges it
// against the image-signer endorsements, and a ProvenanceVerifier checks
// the image's signed DSSE provenance referrer, and the image must be a
// release listed in the signed ClusterManifest. An
// image without a signature runs only under an allow-unsigned grant from
// the runtime's UnsignedImagePolicy. The grant's name is folded into the
// launch policy, so it changes the policy digest, the launch measurement and
// the PCR, and it is recorded in the node measurement log: a launch under
// allow-unsigned can never pass for a signed one.

// ImageVerifier verifies the detached signature of a pinned image digest.
// It returns nil only when the signature verifies under a signer the
// verifier trusts.
type ImageVerifier interface {
	VerifyImageSignature(ctx context.Context, sig *ImageSignature) error
}

// ProvenanceVerifier checks that a signed image carries software-factory
// provenance: a signed DSSE in-toto statement, stored as a registry
// referrer of the image, whose SLSA provenance covers the image digest. It
// returns nil only when such provenance verifies.
type ProvenanceVerifier interface {
	VerifyImageProvenance(ctx context.Context, spec *ContainerSpec) error
}

// UnsignedImagePolicy decides whether a spec may launch an unsigned image.
// It returns the name of the grant that admits the spec (for example the
// tenant or service the operator granted it to) and true, or false to
// refuse. The grant name is recorded in the measurement log.
type UnsignedImagePolicy interface {
	AllowUnsigned(ctx context.Context, spec *ContainerSpec) (grant string, ok bool)
}

// UnsignedImageGrants is an UnsignedImagePolicy keyed by "<tenant>/<trust
// label>": a grant admits an unsigned image only for the authenticated
// tenant's workloads whose spec carries that TrustLabel. Another tenant's
// workload with the same label is not granted, and a request that carries no
// authenticated tenant is refused.
type UnsignedImageGrants map[string]string

// AllowUnsigned implements UnsignedImagePolicy. The tenant is read from ctx.
func (g UnsignedImageGrants) AllowUnsigned(ctx context.Context, spec *ContainerSpec) (string, bool) {
	if spec == nil || spec.TrustLabel == "" {
		return "", false
	}
	tenant, err := tenantctx.FromContext(ctx, "UnsignedImageGrants.AllowUnsigned")
	if err != nil || tenant == "" {
		return "", false
	}
	grant, ok := g[tenant+"/"+spec.TrustLabel]
	if !ok || grant == "" {
		return "", false
	}
	return grant, true
}

// ErrImageUnsigned is returned when a measured launch names an image with
// no signature and no allow-unsigned grant admits it.
var ErrImageUnsigned = errors.New("image is unsigned and no allow-unsigned grant admits it")

// ErrImageSignatureRejected is returned when a measured launch's image
// signature does not verify.
var ErrImageSignatureRejected = errors.New("image signature rejected")

// ImageUnsignedError reports an unsigned image refused at launch.
type ImageUnsignedError struct {
	Image       string
	ImageDigest string
}

func (e *ImageUnsignedError) Error() string {
	return fmt.Sprintf("launch of %s (%s) refused: %v", e.Image, e.ImageDigest, ErrImageUnsigned)
}

// Unwrap returns ErrImageUnsigned.
func (e *ImageUnsignedError) Unwrap() error { return ErrImageUnsigned }

// ImageSignatureRejectedError reports an image signature that failed
// verification, or that could not be verified because no ImageVerifier is
// configured.
type ImageSignatureRejectedError struct {
	Image       string
	ImageDigest string
	Cause       error
}

func (e *ImageSignatureRejectedError) Error() string {
	return fmt.Sprintf("launch of %s (%s) refused: %v: %v", e.Image, e.ImageDigest, ErrImageSignatureRejected, e.Cause)
}

// Unwrap returns ErrImageSignatureRejected and the cause.
func (e *ImageSignatureRejectedError) Unwrap() []error {
	return []error{ErrImageSignatureRejected, e.Cause}
}

// ErrImageProvenance is returned when a measured launch's signed image
// carries no software-factory provenance that verifies.
var ErrImageProvenance = errors.New("image provenance missing or rejected")

// ImageProvenanceError reports a signed image refused for its provenance.
type ImageProvenanceError struct {
	Image       string
	ImageDigest string
	Cause       error
}

func (e *ImageProvenanceError) Error() string {
	return fmt.Sprintf("launch of %s (%s) refused: %v: %v", e.Image, e.ImageDigest, ErrImageProvenance, e.Cause)
}

// Unwrap returns ErrImageProvenance and the cause.
func (e *ImageProvenanceError) Unwrap() []error {
	return []error{ErrImageProvenance, e.Cause}
}

// ClusterManifest is the signed cluster manifest a measured launch checks:
// the list of service releases (image and digest) the cluster may run.
// CheckRelease returns nil only when the spec's pinned image is listed in a
// manifest whose signature verifies.
type ClusterManifest interface {
	CheckRelease(ctx context.Context, spec *ContainerSpec) error
}

// ErrReleaseNotListed is returned when a measured launch's signed image is
// not a release listed in the signed cluster manifest.
var ErrReleaseNotListed = errors.New("image is not a release listed in the signed cluster manifest")

// ReleaseNotListedError reports a signed image refused because the signed
// cluster manifest does not list it.
type ReleaseNotListedError struct {
	Image       string
	ImageDigest string
	Cause       error
}

func (e *ReleaseNotListedError) Error() string {
	return fmt.Sprintf("launch of %s (%s) refused: %v: %v", e.Image, e.ImageDigest, ErrReleaseNotListed, e.Cause)
}

// Unwrap returns ErrReleaseNotListed and the cause.
func (e *ReleaseNotListedError) Unwrap() []error {
	return []error{ErrReleaseNotListed, e.Cause}
}
