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

package attesting

import (
	"context"
	"errors"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// TPMAttestingOption configures a TPMAttestingRuntime.
type TPMAttestingOption func(*TPMAttestingRuntime)

// WithImageVerifier sets the verifier a measured launch's image signature
// is checked with. Without one, no signed image can be admitted.
func WithImageVerifier(v container.ImageVerifier) TPMAttestingOption {
	return func(r *TPMAttestingRuntime) { r.images = v }
}

// WithProvenanceVerifier sets the verifier a measured launch's image
// provenance is checked with. Without one, no signed image can be admitted.
func WithProvenanceVerifier(v container.ProvenanceVerifier) TPMAttestingOption {
	return func(r *TPMAttestingRuntime) { r.provenance = v }
}

// WithUnsignedImagePolicy sets the policy that may grant an unsigned image
// a measured launch. Without one, every unsigned image is refused.
func WithUnsignedImagePolicy(p container.UnsignedImagePolicy) TPMAttestingOption {
	return func(r *TPMAttestingRuntime) { r.unsigned = p }
}

// WithMinimumTrustLevel sets the runtime's trust floor: a launch whose spec
// asks for a lower trust level (TrustLevelDefault included) is refused with a
// LaunchTrustFloorError instead of running unmeasured. TrustLevelDefault, the
// zero value, sets no floor.
func WithMinimumTrustLevel(level container.TrustLevel) TPMAttestingOption {
	return func(r *TPMAttestingRuntime) { r.minLevel = level }
}

// errNoImageVerifier is the cause when a signed image meets a runtime with
// no ImageVerifier.
var errNoImageVerifier = errors.New("no image verifier is configured")

// errNoProvenanceVerifier is the cause when a signed image meets a runtime
// with no ProvenanceVerifier.
var errNoProvenanceVerifier = errors.New("no provenance verifier is configured")

// WithClusterManifest sets the signed cluster manifest a measured launch's
// image must be listed in. Without one, no signed image can be admitted.
func WithClusterManifest(m container.ClusterManifest) TPMAttestingOption {
	return func(r *TPMAttestingRuntime) { r.manifest = m }
}

// errNoClusterManifest is the cause when a signed image meets a runtime with
// no ClusterManifest.
var errNoClusterManifest = errors.New("no signed cluster manifest is configured")

// admitImage applies default deny to a measured launch and returns the
// launch policy it runs under: the spec's policy, plus the allow-unsigned
// grant when one admitted an unsigned image.
func (r *TPMAttestingRuntime) admitImage(ctx context.Context, spec *container.ContainerSpec) (container.LaunchPolicy, error) {
	policy, err := container.LaunchPolicyOf(spec)
	if err != nil {
		return container.LaunchPolicy{}, err
	}
	digest := spec.ResolvedImageDigest()
	if spec.ImageSignature != nil {
		cause := errNoImageVerifier
		if r.images != nil {
			cause = r.images.VerifyImageSignature(ctx, spec.ImageSignature)
		}
		if cause != nil {
			return container.LaunchPolicy{}, &container.ImageSignatureRejectedError{Image: spec.Image, ImageDigest: digest, Cause: cause}
		}
		cause = errNoProvenanceVerifier
		if r.provenance != nil {
			cause = r.provenance.VerifyImageProvenance(ctx, spec)
		}
		if cause != nil {
			return container.LaunchPolicy{}, &container.ImageProvenanceError{Image: spec.Image, ImageDigest: digest, Cause: cause}
		}
		cause = errNoClusterManifest
		if r.manifest != nil {
			cause = r.manifest.CheckRelease(ctx, spec)
		}
		if cause != nil {
			return container.LaunchPolicy{}, &container.ReleaseNotListedError{Image: spec.Image, ImageDigest: digest, Cause: cause}
		}
		return policy, nil
	}
	if r.unsigned != nil {
		grant, ok := r.unsigned.AllowUnsigned(ctx, spec)
		if ok && strings.TrimSpace(grant) == "" {
			// A grant with no name cannot be audited in the measurement
			// log, so a policy that answers ok with no name admits nothing.
			r.logger.Warnf("measured launch: unsigned-image policy granted %s with an empty grant name; refused",
				spec.PinnedImageReference())
			ok = false
		}
		if ok {
			policy.AllowUnsigned = grant
			r.logger.Warnf("measured launch: AUDIT allow-unsigned grant %q admits unsigned image %s (trust label %q)",
				grant, spec.PinnedImageReference(), spec.TrustLabel)
			return policy, nil
		}
	}
	return container.LaunchPolicy{}, &container.ImageUnsignedError{Image: spec.Image, ImageDigest: digest}
}
