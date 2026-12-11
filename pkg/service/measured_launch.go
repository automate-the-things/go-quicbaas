package service

import (
	stderrors "errors"
	"fmt"
	"os"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// MeasuredLaunchConfig is what a host supplies for measured container
// launches: its TPM (go-trusted-platform implements HostTPM) and the
// runtime the launches run on. The Verifier side — appraisal, image
// signatures, provenance and the cluster manifest — is wired by
// NewMeasuredLaunchRuntime over the Verifier's own store.
type MeasuredLaunchConfig struct {
	// TPM records and extends each launch measurement. Required.
	TPM orchestration.HostTPM

	// Runtime is the container runtime the launches run on. Nil selects
	// the host's Docker or Podman (orchestration.NewExecContainerRuntime).
	Runtime orchestration.ContainerRuntime

	// Provenance fetches the software-factory provenance referrers of an
	// image. Nil refuses every signed launch for want of provenance.
	Provenance ProvenanceSource

	// Builders are the builder IDs whose provenance is accepted. Empty
	// accepts any builder the provenance signer vouches for.
	Builders []string

	// Unsigned is the audited allow-unsigned policy. Nil is default deny:
	// every unsigned image is refused.
	Unsigned orchestration.UnsignedImagePolicy

	// Node names this host's measurement log record in the store. Empty
	// selects the host name.
	Node string

	// LogStore persists the node measurement log. Nil selects the
	// Verifier's go-qrdb store (NewMeasurementLogStore) under Node.
	LogStore orchestration.MeasurementLogStore
}

// ErrMeasuredLaunchConfig is returned by NewMeasuredLaunchRuntime when the
// configuration lacks a TPM, a store or a logger.
var ErrMeasuredLaunchConfig = stderrors.New("measured launch: a TPM, an attestation store and a logger are required")

// ErrMeasuredLaunchWithAttestor is returned when a service is built with
// both WithMeasuredLaunch and WithContainerAttestor: each fills the one
// container attestor seam.
var ErrMeasuredLaunchWithAttestor = stderrors.New("measured launch and a container attestor are exclusive")

// ErrMeasuredLaunchWithVerifier is returned when a service is built with
// both WithMeasuredLaunch and WithAttestationVerifier. Measured launch
// admits images against the in-tree attestation store (endorsements and
// reference values), while an injected Verifier owns the endorsement and
// reference-values verbs on every transport: with both, a revocation made
// through the Verifier would never reach launch admission. Launch admission
// moves onto the Verifier with go-xkms#1608; until then the two are refused
// together.
var ErrMeasuredLaunchWithVerifier = stderrors.New("measured launch and an injected attestation verifier are exclusive: launch admission reads the in-tree store the verifier does not write")

// resolveContainerAttestor returns the attestor behind AttestContainer:
// the measured-launch runtime over store when WithMeasuredLaunch was set,
// else the application's own attestor (or none), and the runtime it built
// (nil without measured launch).
func (b *serviceBuilder) resolveContainerAttestor(store AttestationStore, logger interfaces.Logger) (ContainerAttestor, *orchestration.TPMAttestingRuntime, error) {
	if b.measuredLaunch == nil {
		return b.containerAttestor, nil, nil
	}
	if b.containerAttestor != nil {
		return nil, nil, ErrMeasuredLaunchWithAttestor
	}
	if b.attestationVerifier != nil {
		return nil, nil, ErrMeasuredLaunchWithVerifier
	}
	rt, err := NewMeasuredLaunchRuntime(store, *b.measuredLaunch, logger)
	if err != nil {
		return nil, nil, err
	}
	return NewRuntimeContainerAttestor(rt), rt, nil
}

// MeasuredLaunchRuntimeProvider is the optional side of a QuicBaaS that
// built a measured-launch runtime (WithMeasuredLaunch). A co-located fleet
// node launches through that one instance, so the launches it records are
// the ones AttestContainer finds.
type MeasuredLaunchRuntimeProvider interface {
	// MeasuredLaunchRuntime returns the runtime, or nil without
	// WithMeasuredLaunch.
	MeasuredLaunchRuntime() *orchestration.TPMAttestingRuntime
}

// MeasuredLaunchRuntime returns the measured-launch runtime this service
// attests containers through, or nil when WithMeasuredLaunch was not set.
func (s *quicBaaS) MeasuredLaunchRuntime() *orchestration.TPMAttestingRuntime {
	return s.measuredLaunchRuntime
}

// NewMeasuredLaunchRuntime returns the measured-launch runtime for a host:
// every launch is measured into the node measurement log and extended
// through cfg.TPM, quotes are appraised by the Verifier over store
// (NewHostAppraiser), and a launch is admitted only when its image
// signature verifies (NewImageVerifier), its provenance verifies
// (NewProvenanceVerifier) and the signed cluster manifest lists it
// (NewClusterManifests), or when cfg.Unsigned grants an audited exception.
// The runtime's trust floor is TrustLevelMeasured: every launch through it
// must ask for the measured tier, and a spec asking for a lower tier (or
// TrustLevelDefault) is refused with orchestration.LaunchTrustFloorError
// instead of running unmeasured.
func NewMeasuredLaunchRuntime(store AttestationStore, cfg MeasuredLaunchConfig, logger interfaces.Logger, opts ...AttestationOption) (*orchestration.TPMAttestingRuntime, error) {
	if store == nil || cfg.TPM == nil || logger == nil {
		return nil, ErrMeasuredLaunchConfig
	}
	base := cfg.Runtime
	if base == nil {
		rt, err := orchestration.NewExecContainerRuntime(logger)
		if err != nil {
			return nil, fmt.Errorf("measured launch: container runtime: %w", err)
		}
		base = rt
	}
	appraiser, err := NewHostAppraiser(store, opts...)
	if err != nil {
		return nil, err
	}
	images, err := NewImageVerifier(store, opts...)
	if err != nil {
		return nil, err
	}
	manifests, err := NewClusterManifests(store, opts...)
	if err != nil {
		return nil, err
	}
	runtimeOpts := []orchestration.TPMAttestingOption{
		orchestration.WithImageVerifier(images),
		orchestration.WithClusterManifest(manifests),
		orchestration.WithMinimumTrustLevel(orchestration.TrustLevelMeasured),
	}
	if cfg.Provenance != nil {
		prov, err := NewProvenanceVerifier(store, cfg.Provenance, cfg.Builders, opts...)
		if err != nil {
			return nil, err
		}
		runtimeOpts = append(runtimeOpts, orchestration.WithProvenanceVerifier(prov))
	}
	if cfg.Unsigned != nil {
		runtimeOpts = append(runtimeOpts, orchestration.WithUnsignedImagePolicy(cfg.Unsigned))
	}
	logStore := cfg.LogStore
	if logStore == nil {
		node := cfg.Node
		if node == "" {
			if node, err = os.Hostname(); err != nil {
				return nil, fmt.Errorf("measured launch: node name: %w", err)
			}
		}
		if logStore, err = NewMeasurementLogStore(store, node); err != nil {
			return nil, err
		}
	}
	runtimeOpts = append(runtimeOpts, orchestration.WithMeasurementLogStore(logStore))
	return orchestration.NewTPMAttestingRuntime(base, cfg.TPM, appraiser, logger, runtimeOpts...)
}
