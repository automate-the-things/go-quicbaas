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

// Package orchestration re-exports the container-trust surface of
// go-quicbaas/pkg/orchestration as type aliases, so a consumer bound to the
// SDK-only boundary can change imports from:
//
//	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
//
// to:
//
//	"github.com/jeremyhahn/go-quicbaas/sdk/go/orchestration"
//
// without any type conversion. It adds NO behavior: every identifier here is
// an alias, a constant copy, or a variable bound to the upstream value. A
// value produced by pkg/orchestration is the same value here, so errors.Is,
// errors.As and type assertions work across the boundary unchanged.
//
// # Coverage
//
// The three trust tiers of the standalone trusted-agent model and the seams
// a Tier-3 consumer (go-trusted-platform: device registry, scheduled
// re-attestation, quarantine, golden-PCR policy) fills:
//
//   - The trust axis — TrustLevel, TrustPolicy, TrustCapabilities,
//     ResolveTrustLevel and TrustLevelViolationError.
//   - Tier 0, image identity pinning — ContainerSpec, ContainerMount,
//     ImageSignature, ValidateImageDigest, SplitImageReference and the
//     deterministic ContainerConfigDigest.
//   - Tiers 1 and 2, host TPM attestation and measured launch — HostTPM,
//     AttestingContainerRuntime, ContainerAttestation, LaunchMeasurement and
//     the reference TPMAttestingRuntime.
//   - The runtime seam itself — ContainerRuntime, InteractiveProcess and the
//     default exec-backed ExecContainerRuntime.
//   - The sandbox provider seam, which runs units of the `confidential-vm`
//     isolation class — SandboxProvider, SandboxProviderRegistry and
//     ErrSandboxProviderRegistration.
//   - Every typed error and Err* sentinel those paths return.
//
// # Completeness contract
//
// Closure, not totality: every exported pkg/orchestration identifier
// reachable from an alias declared here — through an interface method
// signature, an exported struct field, or a constructor parameter — is itself
// aliased here. A consumer that can name a type can therefore always name
// every argument it must supply. The wider pkg/orchestration surface
// (sessions, jobs, workflows, agent backends) is deliberately out of scope;
// it is server-side orchestration, not container trust.
//
// The compile-time fidelity assertions at the bottom of this file break the
// build when an upstream signature drifts away from what is documented here.
package orchestration

import (
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/internal/containerruntime/attesting"
	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/container/execruntime"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	pkgorch "github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// Trust axis
// =============================================================================

// TrustLevel selects the integrity tier required of an agent execution on a
// per-request basis. It is the trust-axis counterpart of SandboxMode.
type TrustLevel = container.TrustLevel

// Trust levels, lowest tier first. TrustLevelDefault is the zero value and
// defers to the server's TrustPolicy.
const (
	// TrustLevelDefault lets the server resolve the effective level from its
	// configured TrustPolicy and any tenant override.
	TrustLevelDefault = container.TrustLevelDefault

	// TrustLevelNone requires no integrity guarantee.
	TrustLevelNone = container.TrustLevelNone

	// TrustLevelPinned is Tier 0: launch and verify by immutable content
	// digest. Requires no hardware.
	TrustLevelPinned = container.TrustLevelPinned

	// TrustLevelAttested is Tier 1: Tier 0 plus a host TPM quote verified
	// against the expected PCR set.
	TrustLevelAttested = container.TrustLevelAttested

	// TrustLevelMeasured is Tier 2: Tier 1 plus measured launch.
	TrustLevelMeasured = container.TrustLevelMeasured
)

// ParseTrustLevel decodes a string (as produced by TrustLevel.String) back
// into a TrustLevel. Empty string maps to TrustLevelDefault.
var ParseTrustLevel = container.ParseTrustLevel

// TrustPolicy is the server-side policy governing how TrustLevelDefault
// resolves and which explicit levels are permitted.
type TrustPolicy = container.TrustPolicy

// Trust policies. TrustPolicyOptIn is the zero value.
const (
	// TrustPolicyOptIn resolves DEFAULT to TrustLevelNone and rejects
	// nothing.
	TrustPolicyOptIn = container.TrustPolicyOptIn

	// TrustPolicyPinned resolves DEFAULT to TrustLevelPinned and forbids
	// TrustLevelNone.
	TrustPolicyPinned = container.TrustPolicyPinned

	// TrustPolicyAttested resolves DEFAULT to TrustLevelAttested and forbids
	// anything below it.
	TrustPolicyAttested = container.TrustPolicyAttested

	// TrustPolicyMeasured resolves DEFAULT to TrustLevelMeasured and forbids
	// anything below it.
	TrustPolicyMeasured = container.TrustPolicyMeasured
)

// ParseTrustPolicy decodes a string (as produced by TrustPolicy.String) back
// into a TrustPolicy. Empty string maps to TrustPolicyOptIn.
var ParseTrustPolicy = container.ParseTrustPolicy

// TrustCapabilities describes what the target host can actually prove. The
// zero value advertises no capability, so a required tier fails closed.
type TrustCapabilities = container.TrustCapabilities

// ResolveTrustLevel resolves the effective trust level for a request given the
// server policy, an optional tenant override, and the host's capabilities.
// Resolution is deny-by-default in both directions.
var ResolveTrustLevel = container.ResolveTrustLevel

// TrustLevelViolationError signals that a requested TrustLevel cannot be
// satisfied under the active TrustPolicy or on the target host.
type TrustLevelViolationError = container.TrustLevelViolationError

// =============================================================================
// Tier 0 — container spec, image identity and configuration digest
// =============================================================================

// ContainerSpec defines a container to run, including the trust fields. Every
// trust field is inert at its zero value.
type ContainerSpec = container.ContainerSpec

// ContainerMount defines a mount between host and container. Its Type field
// names the mount kind and participates in ContainerConfigDigest, so a
// consumer does not need to smuggle the kind through a label to have it
// measured.
type ContainerMount = container.ContainerMount

// ContainerDevice is a host device node passed into a broker-class container.
type ContainerDevice = container.ContainerDevice

// PrivilegeClassBroker is the privilege class that may carry devices: the
// boot node and its NBD export, which reach raw volumes through them.
const PrivilegeClassBroker = container.PrivilegeClassBroker

// ErrDevicePassthroughDenied reports devices or a raw volume outside the
// broker class.
var ErrDevicePassthroughDenied = container.ErrDevicePassthroughDenied

// ContainerDevices returns the device passthrough for the raw volumes among
// the attached ones.
var ContainerDevices = pkgorch.ContainerDevices

// Coordination for replicated volumes: go-blockstore's common.Coordinator and
// HA controller, with the two coordinators go-quicbaas supplies.
type (
	// VolumeCoordinator is the lease, KV and watch primitive replicated
	// volumes elect their primary with.
	VolumeCoordinator = pkgorch.VolumeCoordinator
	// VolumeLease is a held lease from a VolumeCoordinator.
	VolumeLease = pkgorch.VolumeLease
	// VolumeCoordinatorEvent is one change delivered by VolumeCoordinator.Watch.
	VolumeCoordinatorEvent = pkgorch.VolumeCoordinatorEvent
	// VolumeHAConfig configures the HA controller.
	VolumeHAConfig = pkgorch.VolumeHAConfig
	// VolumeHAController elects the primary of each replicated volume.
	VolumeHAController = pkgorch.VolumeHAController
	// QRDBVolumeCoordinator coordinates over a raft-mode go-qrdb, across nodes.
	QRDBVolumeCoordinator = pkgorch.QRDBVolumeCoordinator
	// LocalVolumeCoordinator coordinates within one process, for a
	// single-node deployment.
	LocalVolumeCoordinator = pkgorch.LocalVolumeCoordinator
)

// ErrVolumeLeaseHeld is returned by AcquireLease when another holder owns
// the key.
var ErrVolumeLeaseHeld = pkgorch.ErrVolumeLeaseHeld

var (
	// NewVolumeHAController returns the HA controller for a replicated
	// provider, electing through a coordinator.
	NewVolumeHAController = pkgorch.NewVolumeHAController
	// NewQRDBVolumeCoordinator adapts a connected go-qrdb client.
	NewQRDBVolumeCoordinator = pkgorch.NewQRDBVolumeCoordinator
	// NewLocalVolumeCoordinator returns an in-process coordinator.
	NewLocalVolumeCoordinator = pkgorch.NewLocalVolumeCoordinator
)

// ContainerUlimit is one per-process resource limit inside a container
// (ContainerSpec.Ulimits, emitted as --ulimit name=soft:hard). Ulimits
// participate in ContainerConfigDigest, sorted by name.
type ContainerUlimit = container.ContainerUlimit

// Mount kinds accepted by ContainerMount.Type. The empty string keeps the
// untyped short form (-v source:target[:ro]).
const (
	// MountTypeBind mounts a host path into the container.
	MountTypeBind = container.MountTypeBind

	// MountTypeVolume mounts a runtime-managed named volume.
	MountTypeVolume = container.MountTypeVolume

	// MountTypeTmpfs mounts a kernel tmpfs, which has no host source.
	MountTypeTmpfs = container.MountTypeTmpfs
)

// ImageSignature carries detached endorsement material for a pinned image
// digest: a signature over the canonical digest string plus the signer chain.
type ImageSignature = container.ImageSignature

// DigestAlgorithmSHA256 is the only OCI content-digest algorithm the trust
// layer accepts.
const DigestAlgorithmSHA256 = container.DigestAlgorithmSHA256

// ValidateImageDigest checks that digest is a canonical OCI SHA-256 content
// digest of the form "sha256:<64 lowercase hex characters>".
var ValidateImageDigest = container.ValidateImageDigest

// SplitImageReference splits an OCI image reference into its repository part
// and its content digest, reporting whether the reference was pinned.
var SplitImageReference = container.SplitImageReference

// ImageRepository returns the repository portion of an image reference with
// any content digest removed. The tag, when present, is preserved.
var ImageRepository = container.ImageRepository

// ContainerConfigDigest returns a deterministic SHA-256 digest over the parts
// of a spec that determine what the container executes, what it can see and
// what it is allowed to do — including ContainerSpec.Privileged, CapAdd,
// CapDrop, PidsLimit, Ulimits and each mount's Type. It is the value extended into a PCR at
// measured launch, so it must be reproducible across launches of the same
// approved configuration; capability lists are sorted before hashing so their
// order is not significant.
var ContainerConfigDigest = container.ContainerConfigDigest

// =============================================================================
// Tiers 1 and 2 — host attestation and measured launch
// =============================================================================

// MaxPCRIndex is the highest PCR index a TCG PC Client TPM exposes.
const MaxPCRIndex = container.MaxPCRIndex

// MeasurementPCRDefault is the PCR index used for measured launch when a spec
// does not name one. PCR 23 is the TCG PC Client application-support
// register, which provisioning leaves at its reset value.
const MeasurementPCRDefault = container.MeasurementPCRDefault

// DefaultMeasurementBank is the PCR bank used for measured launch when a spec
// does not name one.
const DefaultMeasurementBank = container.DefaultMeasurementBank

// HostTPM is the narrow TPM capability the attesting container runtime needs:
// Quote, ReadPCRs and ExtendPCR. It is satisfied as-is by go-xkms *tpm2.TPM2
// and by its software simulator.
type HostTPM = container.HostTPM

// TPMQuote is the go-xkms TPM 2.0 quote returned by HostTPM.Quote. Re-exported
// so a consumer can implement HostTPM without importing go-xkms directly.
type TPMQuote = xkmssdk.Quote

// PCRBank is a go-xkms PCR bank returned by HostTPM.ReadPCRs.
type PCRBank = xkmssdk.PCRBank

// PCR is a single go-xkms PCR index/value pair carried in a PCRBank.
type PCR = xkmssdk.PCR

// ContainerAttestation is the self-contained evidence produced by
// AttestingContainerRuntime.Attest: quote, nonce, PCR values and the identity
// of what was launched.
type ContainerAttestation = container.ContainerAttestation

// LaunchMeasurement returns the byte string extended into the measurement PCR
// for a spec, binding image digest, configuration digest and trust label.
var LaunchMeasurement = container.LaunchMeasurement

// LaunchPolicy is the policy a measured launch ran under; its digest is the
// policy hash bound into LaunchMeasurement.
type LaunchPolicy = container.LaunchPolicy

// LaunchPolicyOf returns the launch policy a spec runs under.
var LaunchPolicyOf = container.LaunchPolicyOf

// LaunchPolicyDigest returns the policy hash of a spec's launch.
var LaunchPolicyDigest = container.LaunchPolicyDigest

// MeasurementLog is the node's append-only, hash-chained log of measured
// launches; TPMAttestingRuntime.MeasurementLog returns the runtime's log.
type MeasurementLog = attesting.MeasurementLog

// MeasurementLogEntry is one entry of a MeasurementLog. A measured
// ContainerAttestation carries the node's entries in MeasurementLog.
type MeasurementLogEntry = container.MeasurementLogEntry

// MeasurementLogError reports a log that fails verification or replay.
type MeasurementLogError = container.MeasurementLogError

// Measurement log entry kinds.
const (
	MeasurementLogLaunch = container.MeasurementLogLaunch
	MeasurementLogAnchor = container.MeasurementLogAnchor
)

// NewMeasurementLog returns an empty node measurement log.
var NewMeasurementLog = attesting.NewMeasurementLog

// VerifyMeasurementLog checks a log's numbering and hash chain.
var VerifyMeasurementLog = container.VerifyMeasurementLog

// ReplayMeasurementLog verifies a log and returns the value it replays to
// for one PCR register; the Verifier compares it with the quoted value.
var ReplayMeasurementLog = container.ReplayMeasurementLog

// MeasurementLogStore persists a node's measurement log across agent
// restarts; WithMeasurementLogStore attaches one to the attesting runtime.
type MeasurementLogStore = container.MeasurementLogStore

// WithMeasurementLogStore persists the node measurement log: written before
// each measured launch returns, restored only while it replays to the TPM.
var WithMeasurementLogStore = attesting.WithMeasurementLogStore

// AttestingContainerRuntime is the trusted-computing seam: a ContainerRuntime
// that can additionally prove what it launched and where. Callers detect it
// with a type assertion rather than requiring every runtime to carry a TPM.
type AttestingContainerRuntime = container.AttestingContainerRuntime

// TPMAttestingRuntime is the standalone Tier 1 / Tier 2 runtime: it delegates
// container operations to a base runtime and adds host attestation and
// measured launch by composing the go-xkms SDK's TPM.
type TPMAttestingRuntime = attesting.TPMAttestingRuntime

// NewTPMAttestingRuntime wraps base with TPM-backed attestation. base supplies
// Tier 0, tpm supplies Tiers 1 and 2, and appraiser is the Verifier the host
// quote is appraised by (service.NewHostAppraiser); all four arguments are
// required.
var NewTPMAttestingRuntime = attesting.NewTPMAttestingRuntime

// LaunchMeasurementUnder is LaunchMeasurement under an explicit launch
// policy, such as one carrying an allow-unsigned grant.
var LaunchMeasurementUnder = container.LaunchMeasurementUnder

// TPMAttestingOption configures a TPMAttestingRuntime.
type TPMAttestingOption = attesting.TPMAttestingOption

// ImageVerifier verifies a measured launch's image signature (default deny).
type ImageVerifier = container.ImageVerifier

// UnsignedImagePolicy may grant an unsigned image a measured launch; the
// grant is folded into the launch policy and recorded in the log.
type UnsignedImagePolicy = container.UnsignedImagePolicy

// UnsignedImageGrants is an UnsignedImagePolicy keyed by "<tenant>/<trust
// label>": a grant admits only the authenticated tenant's workloads with that
// label, and a request without a tenant is refused.
type UnsignedImageGrants = container.UnsignedImageGrants

// ImageUnsignedError reports an unsigned image refused at launch.
type ImageUnsignedError = container.ImageUnsignedError

// ImageSignatureRejectedError reports an image signature that did not verify.
type ImageSignatureRejectedError = container.ImageSignatureRejectedError

// WithImageVerifier sets the runtime's ImageVerifier.
var WithImageVerifier = attesting.WithImageVerifier

// WithUnsignedImagePolicy sets the runtime's allow-unsigned policy.
var WithUnsignedImagePolicy = attesting.WithUnsignedImagePolicy

// ProvenanceVerifier checks a signed image's software-factory provenance
// (a signed DSSE referrer) at a measured launch.
type ProvenanceVerifier = container.ProvenanceVerifier

// ImageProvenanceError reports a signed image refused for its provenance.
type ImageProvenanceError = container.ImageProvenanceError

// WithProvenanceVerifier sets the runtime's ProvenanceVerifier.
var WithProvenanceVerifier = attesting.WithProvenanceVerifier

// ErrImageProvenance is the refusal of a signed image without provenance
// that verifies.
var ErrImageProvenance = container.ErrImageProvenance

// ClusterManifest is the signed cluster manifest a measured launch's image
// must be listed in.
type ClusterManifest = container.ClusterManifest

// ReleaseNotListedError reports a signed image the cluster manifest does
// not list.
type ReleaseNotListedError = container.ReleaseNotListedError

// WithClusterManifest sets the runtime's ClusterManifest.
var WithClusterManifest = attesting.WithClusterManifest

// ErrReleaseNotListed is the refusal of a signed image the signed cluster
// manifest does not list.
var ErrReleaseNotListed = container.ErrReleaseNotListed

// ErrImageUnsigned and ErrImageSignatureRejected are the default-deny
// refusals of a measured launch.
var (
	ErrImageUnsigned          = container.ErrImageUnsigned
	ErrImageSignatureRejected = container.ErrImageSignatureRejected
)

// HostAppraiser is the seam through which a TPMAttestingRuntime hands bound
// host evidence to the Verifier, which appraises it against reference values
// stored by name.
type HostAppraiser = container.HostAppraiser

// HostEvidence is the bound host evidence handed to a HostAppraiser.
type HostEvidence = container.HostEvidence

// HostAppraisal is the Verifier's verdict on a HostEvidence.
type HostAppraisal = container.HostAppraisal

// HostAppraisalFailure is one appraisal check that did not pass.
type HostAppraisalFailure = container.HostAppraisalFailure

// PCRDivergence is one PCR whose quoted value the reference values do not
// admit.
type PCRDivergence = container.PCRDivergence

// =============================================================================
// Container runtime seam
// =============================================================================

// ContainerRuntime abstracts OCI container operations. It covers Tier 0 and
// nothing above it; attestation lives on AttestingContainerRuntime.
type ContainerRuntime = container.ContainerRuntime

// InteractiveProcess is a running interactive container with stdio pipes,
// returned by ContainerRuntime.RunInteractive.
type InteractiveProcess = container.InteractiveProcess

// ExecSpec is one command run inside a container that is already running:
// the argument vector, an environment added to the container's own, the
// working directory inside the container, and stdin.
type ExecSpec = container.ExecSpec

// ExecResult is what one command did. A non-zero ExitCode is the command's
// answer, not an error — an error from Exec means it could not be run.
type ExecResult = container.ExecResult

// ExecContainerRuntime is the default runtime; it shells out to docker or
// podman and implements Tier 0.
type ExecContainerRuntime = execruntime.ExecContainerRuntime

// SandboxProvider runs units of the `confidential-vm` isolation class, each in
// a confidential VM of its own, on the platform its PlatformClass names.
type SandboxProvider = pkgorch.SandboxProvider

// SandboxProviderRegistry holds a node's sandbox providers, one for each
// platform class. The zero value is ready to use.
type SandboxProviderRegistry = pkgorch.SandboxProviderRegistry

// Container runtime command names accepted by NewExecContainerRuntimeWithCommand.
const (
	// RuntimeDocker is the docker container runtime command.
	RuntimeDocker = execruntime.RuntimeDocker

	// RuntimePodman is the podman container runtime command.
	RuntimePodman = execruntime.RuntimePodman
)

// Volumes: go-blockstore block volumes for workloads. go-blockstore supplies
// the volumes; a consumer such as go-trusted-platform's NBD export takes the
// claims and attached volumes through these aliases and adds the transport.

// VolumeProvider is go-blockstore's volume lifecycle surface: provision,
// grow-only resize, attach to a device path, mount, release.
type VolumeProvider = pkgorch.VolumeProvider

// ReplicatedVolumeProvider adds promote/demote for replicated volumes.
type ReplicatedVolumeProvider = pkgorch.ReplicatedVolumeProvider

// VolumeSpec is what a provider provisions.
type VolumeSpec = pkgorch.VolumeSpec

// Volume is a provisioned volume.
type Volume = pkgorch.Volume

// VolumeStatus is a volume's observed state.
type VolumeStatus = pkgorch.VolumeStatus

// VolumeAttachInfo is the result of attaching a volume to a node.
type VolumeAttachInfo = pkgorch.VolumeAttachInfo

// VolumeMountOptions controls how a provider mounts a volume.
type VolumeMountOptions = pkgorch.VolumeMountOptions

// VolumeNodeID names the node a volume is attached to.
type VolumeNodeID = pkgorch.VolumeNodeID

// VolumeClaim is a workload's request for one block volume.
type VolumeClaim = container.VolumeClaim

// AttachedVolume is a claim attached on a node: its device path and, for a
// filesystem claim, its host mount.
type AttachedVolume = pkgorch.AttachedVolume

// VolumeAttacher attaches workload volumes on one node.
type VolumeAttacher = pkgorch.VolumeAttacher

var (
	// NewVolumeProvider constructs a named go-blockstore provider.
	NewVolumeProvider = pkgorch.NewVolumeProvider

	// NewVolumeAttacher returns an attacher for one node.
	NewVolumeAttacher = pkgorch.NewVolumeAttacher

	// ContainerMounts returns the bind mounts of attached filesystem volumes.
	ContainerMounts = pkgorch.ContainerMounts
)

// Volume sentinels, shared with pkg/orchestration and go-blockstore.
var (
	ErrVolumeNotFound        = pkgorch.ErrVolumeNotFound
	ErrVolumeAlreadyExists   = pkgorch.ErrVolumeAlreadyExists
	ErrVolumeNotAttached     = pkgorch.ErrVolumeNotAttached
	ErrVolumeUnsupported     = pkgorch.ErrVolumeUnsupported
	ErrVolumeInvalidArgument = pkgorch.ErrVolumeInvalidArgument
	ErrVolumeShrink          = pkgorch.ErrVolumeShrink
	ErrVolumeClaim           = container.ErrVolumeClaim
)

// Volume signatures and aliases, checked in both directions.
var (
	_ func(string, map[string]string) (VolumeProvider, error)             = NewVolumeProvider
	_ func(VolumeProvider, VolumeNodeID, string) (*VolumeAttacher, error) = NewVolumeAttacher
	_ func([]AttachedVolume) []ContainerMount                             = ContainerMounts
	_ pkgorch.VolumeProvider                                              = (VolumeProvider)(nil)
	_ VolumeProvider                                                      = (pkgorch.VolumeProvider)(nil)
	_ *container.VolumeClaim                                              = (*VolumeClaim)(nil)
	_ *VolumeClaim                                                        = (*container.VolumeClaim)(nil)
	_ *pkgorch.AttachedVolume                                             = (*AttachedVolume)(nil)
	_ *AttachedVolume                                                     = (*pkgorch.AttachedVolume)(nil)
)

// NewExecContainerRuntime creates a runtime that auto-detects docker or
// podman, preferring docker.
var NewExecContainerRuntime = execruntime.NewExecContainerRuntime

// NewExecContainerRuntimeWithCommand creates a runtime bound to a specific
// container runtime command.
var NewExecContainerRuntimeWithCommand = execruntime.NewExecContainerRuntimeWithCommand

// Logger is the structured logger the container runtime constructors require.
// Re-exported so a consumer can name the parameter without importing
// go-quicbaas/pkg/interfaces.
type Logger = interfaces.Logger

// =============================================================================
// Typed errors and sentinels
// =============================================================================

// Trust-layer sentinels. Values are shared with pkg/orchestration, so
// errors.Is matches errors raised anywhere in the stack.
var (
	// ErrImageNotPinned indicates a spec requires a content-digest pin but
	// supplies only a mutable tag.
	ErrImageNotPinned = container.ErrImageNotPinned

	// ErrImageDigestMismatch indicates the image a runtime resolved does not
	// match the pinned content digest.
	ErrImageDigestMismatch = container.ErrImageDigestMismatch

	// ErrImageDigestUnresolved indicates the runtime could not determine the
	// content digest of an image.
	ErrImageDigestUnresolved = container.ErrImageDigestUnresolved

	// ErrAttestationUnavailable indicates the attestation capability a trust
	// tier requires is not present on this host.
	ErrAttestationUnavailable = container.ErrAttestationUnavailable

	// ErrPCRMismatch indicates a quoted PCR does not match its expected value.
	ErrPCRMismatch = container.ErrPCRMismatch

	// ErrHostNotVerified indicates the Verifier did not verify the host
	// evidence against the named reference values.
	ErrHostNotVerified = container.ErrHostNotVerified

	// ErrMeasurementFailed indicates the measured-launch PCR extension failed.
	ErrMeasurementFailed = container.ErrMeasurementFailed

	// ErrMeasurementRegisterNotReset indicates a measured launch found its register not at reset.
	ErrMeasurementRegisterNotReset = container.ErrMeasurementRegisterNotReset

	// ErrQuoteNotBound indicates the PCR values read back from the TPM could
	// not be bound to the signed quote body.
	ErrQuoteNotBound = container.ErrQuoteNotBound

	// ErrQuotedPCRDigestMismatch indicates the PCR digest inside the signed
	// quote does not match a recomputation over the reported PCR values.
	ErrQuotedPCRDigestMismatch = container.ErrQuotedPCRDigestMismatch

	// ErrPCRBankUnavailable indicates the PCR bank a verification step needs
	// is not among the banks the TPM reported.
	ErrPCRBankUnavailable = container.ErrPCRBankUnavailable

	// ErrQuoteFailed indicates the host TPM refused or failed to produce a
	// quote.
	ErrQuoteFailed = container.ErrQuoteFailed
)

// Container runtime sentinels.
var (
	// ErrContainerRuntimeNotAvailable indicates no docker or podman binary
	// was found.
	ErrContainerRuntimeNotAvailable = container.ErrContainerRuntimeNotAvailable

	// ErrContainerStart indicates a failure to start a container.
	ErrContainerStart = container.ErrContainerStart

	// ErrContainerStop indicates a failure to stop a container.
	ErrContainerStop = container.ErrContainerStop

	// ErrContainerNotFound indicates the container does not exist.
	ErrContainerNotFound = container.ErrContainerNotFound

	// ErrContainerImagePull indicates the image could not be pulled.
	ErrContainerImagePull = container.ErrContainerImagePull

	// ErrContainerInteractiveStart indicates a failure to start an
	// interactive container.
	ErrContainerInteractiveStart = container.ErrContainerInteractiveStart

	// ErrContainerExec indicates a command could not be RUN inside a running
	// container. A command that ran and exited non-zero is not this error;
	// its status is on ExecResult.
	ErrContainerExec = container.ErrContainerExec

	// ErrSandboxProviderRegistration is what
	// SandboxProviderRegistry.Register refuses with.
	ErrSandboxProviderRegistration = pkgorch.ErrSandboxProviderRegistration
)

// ErrInvalidInput is the sentinel wrapped by InputValidationError, which every
// validating entry point in this package returns.
var ErrInvalidInput = pkgorch.ErrInvalidInput

// ImageNotPinnedError indicates a spec requires a content-digest pin but the
// image reference carries only a mutable tag.
type ImageNotPinnedError = container.ImageNotPinnedError

// ImageDigestMismatchError indicates the content digest resolved for an image
// does not match the digest the spec pinned.
type ImageDigestMismatchError = container.ImageDigestMismatchError

// ImageDigestUnresolvedError indicates the runtime could not determine the
// content digest of an image, so the pin cannot be verified.
type ImageDigestUnresolvedError = container.ImageDigestUnresolvedError

// ContainerImageDigestMismatchError indicates a container was created from an
// image other than the one its spec pinned.
type ContainerImageDigestMismatchError = container.ContainerImageDigestMismatchError

// AttestationUnavailableError indicates the attestation capability a trust
// tier requires is not present.
type AttestationUnavailableError = container.AttestationUnavailableError

// HostAppraisalError indicates the Verifier did not verify the host evidence
// against the named reference values. It carries the failing checks and, for
// a divergent PCR, its expected and quoted digests.
type HostAppraisalError = container.HostAppraisalError

// ContainerMeasurementError indicates the measured-launch PCR extension
// failed, so the container was not started.
type ContainerMeasurementError = container.ContainerMeasurementError

// QuoteBindingError indicates the PCR values read from the TPM could not be
// tied to the signed quote body, so they are not evidence.
type QuoteBindingError = container.QuoteBindingError

// QuotedPCRDigestMismatchError indicates the pcrDigest inside the signed quote
// disagrees with a recomputation over the PCR values the TPM reported.
type QuotedPCRDigestMismatchError = container.QuotedPCRDigestMismatchError

// PCRBankUnavailableError indicates the PCR bank a verification step requires
// is not one the TPM reported.
type PCRBankUnavailableError = container.PCRBankUnavailableError

// ContainerQuoteError indicates the host TPM refused or failed to produce a
// quote.
type ContainerQuoteError = container.ContainerQuoteError

// ContainerExecError indicates a command could not be run inside a running
// container: the runtime refused, the container was unreachable, or the
// context ended before the command answered.
type ContainerExecError = container.ContainerExecError

// ContainerRuntimeNotAvailableError indicates no docker or podman binary was
// found.
type ContainerRuntimeNotAvailableError = container.ContainerRuntimeNotAvailableError

// ContainerStartError indicates a failure to start a container.
type ContainerStartError = container.ContainerStartError

// ContainerStopError indicates a failure to stop a container.
type ContainerStopError = container.ContainerStopError

// ContainerNotFoundError indicates the container does not exist.
type ContainerNotFoundError = container.ContainerNotFoundError

// ContainerImagePullError indicates the image could not be pulled.
type ContainerImagePullError = container.ContainerImagePullError

// ContainerInteractiveStartError indicates a failure to start an interactive
// container.
type ContainerInteractiveStartError = container.ContainerInteractiveStartError

// InputValidationError indicates invalid input was provided. It is the
// concrete type behind most validation failures in this package.
type InputValidationError = pkgorch.InputValidationError

// CommandError wraps the stderr output from a failed container runtime
// command. It appears as the Cause of ImageDigestUnresolvedError.
type CommandError = execruntime.CommandError

// =============================================================================
// Compile-time fidelity assertions
//
// These break the build when an upstream type or signature drifts away from
// what this package documents, which is the whole point of an alias package:
// a silent upstream change must not silently change the SDK contract.
// =============================================================================

// Interfaces alias in both directions — an alias, unlike a defined type, is
// mutually assignable with its target.
var (
	_ container.ContainerRuntime          = (ContainerRuntime)(nil)
	_ ContainerRuntime                    = (container.ContainerRuntime)(nil)
	_ container.AttestingContainerRuntime = (AttestingContainerRuntime)(nil)
	_ AttestingContainerRuntime           = (container.AttestingContainerRuntime)(nil)
	_ container.HostTPM                   = (HostTPM)(nil)
	_ HostTPM                             = (container.HostTPM)(nil)
	_ container.HostAppraiser             = (HostAppraiser)(nil)
	_ HostAppraiser                       = (container.HostAppraiser)(nil)
	_ pkgorch.SandboxProvider             = (SandboxProvider)(nil)
	_ SandboxProvider                     = (pkgorch.SandboxProvider)(nil)
	_ interfaces.Logger                   = (Logger)(nil)
	_ Logger                              = (interfaces.Logger)(nil)
)

// Structs alias in both directions.
var (
	_ *container.ContainerSpec            = (*ContainerSpec)(nil)
	_ *ContainerSpec                      = (*container.ContainerSpec)(nil)
	_ *container.ContainerMount           = (*ContainerMount)(nil)
	_ *ContainerMount                     = (*container.ContainerMount)(nil)
	_ *container.ContainerUlimit          = (*ContainerUlimit)(nil)
	_ *ContainerUlimit                    = (*container.ContainerUlimit)(nil)
	_ *container.ImageSignature           = (*ImageSignature)(nil)
	_ *container.ContainerAttestation     = (*ContainerAttestation)(nil)
	_ *ContainerAttestation               = (*container.ContainerAttestation)(nil)
	_ *container.InteractiveProcess       = (*InteractiveProcess)(nil)
	_ *container.ExecSpec                 = (*ExecSpec)(nil)
	_ *ExecSpec                           = (*container.ExecSpec)(nil)
	_ *container.ExecResult               = (*ExecResult)(nil)
	_ *ExecResult                         = (*container.ExecResult)(nil)
	_ *attesting.TPMAttestingRuntime      = (*TPMAttestingRuntime)(nil)
	_ *execruntime.ExecContainerRuntime   = (*ExecContainerRuntime)(nil)
	_ *pkgorch.SandboxProviderRegistry    = (*SandboxProviderRegistry)(nil)
	_ *SandboxProviderRegistry            = (*pkgorch.SandboxProviderRegistry)(nil)
	_ *container.TrustCapabilities        = (*TrustCapabilities)(nil)
	_ container.TrustLevel                = TrustLevelMeasured
	_ container.TrustPolicy               = TrustPolicyMeasured
	_ *container.TrustLevelViolationError = (*TrustLevelViolationError)(nil)
)

// The reference implementations still satisfy the seams they are exported for.
var (
	_ AttestingContainerRuntime = (*TPMAttestingRuntime)(nil)
	_ ContainerRuntime          = (*ExecContainerRuntime)(nil)
)

// Function signatures. A var alias silently absorbs an upstream signature
// change; these assertions do not.
var (
	_ func(string) (TrustLevel, error)                                                                            = ParseTrustLevel
	_ func(string) (TrustPolicy, error)                                                                           = ParseTrustPolicy
	_ func(TrustLevel, TrustPolicy, *TrustPolicy, TrustCapabilities) (TrustLevel, error)                          = ResolveTrustLevel
	_ func(string) error                                                                                          = ValidateImageDigest
	_ func(string) (string, string, bool)                                                                         = SplitImageReference
	_ func(string) string                                                                                         = ImageRepository
	_ func(*ContainerSpec) (string, error)                                                                        = ContainerConfigDigest
	_ func(*ContainerSpec) ([]byte, error)                                                                        = LaunchMeasurement
	_ func(*ContainerSpec) (string, error)                                                                        = LaunchPolicyDigest
	_ func([]MeasurementLogEntry) error                                                                           = VerifyMeasurementLog
	_ func([]MeasurementLogEntry, int, string) ([]byte, error)                                                    = ReplayMeasurementLog
	_ func(ContainerRuntime, HostTPM, HostAppraiser, Logger, ...TPMAttestingOption) (*TPMAttestingRuntime, error) = NewTPMAttestingRuntime
	_ func(*ContainerSpec, LaunchPolicy) ([]byte, error)                                                          = LaunchMeasurementUnder
	_ func(ImageVerifier) TPMAttestingOption                                                                      = WithImageVerifier
	_ func(ProvenanceVerifier) TPMAttestingOption                                                                 = WithProvenanceVerifier
	_ func(ClusterManifest) TPMAttestingOption                                                                    = WithClusterManifest
	_ func(UnsignedImagePolicy) TPMAttestingOption                                                                = WithUnsignedImagePolicy
	_ UnsignedImagePolicy                                                                                         = UnsignedImageGrants(nil)
	_ func(Logger) (*ExecContainerRuntime, error)                                                                 = NewExecContainerRuntime
	_ func(string, Logger) (*ExecContainerRuntime, error)                                                         = NewExecContainerRuntimeWithCommand
)

// Errors alias in both directions, so errors.As with either spelling matches
// the same concrete type.
var (
	_ error = (*ContainerExecError)(nil)
	_ error = (*ImageNotPinnedError)(nil)
	_ error = (*ImageDigestMismatchError)(nil)
	_ error = (*ImageDigestUnresolvedError)(nil)
	_ error = (*ContainerImageDigestMismatchError)(nil)
	_ error = (*AttestationUnavailableError)(nil)
	_ error = (*HostAppraisalError)(nil)
	_ error = (*ContainerMeasurementError)(nil)
	_ error = (*ContainerQuoteError)(nil)
	_ error = (*QuoteBindingError)(nil)
	_ error = (*QuotedPCRDigestMismatchError)(nil)
	_ error = (*PCRBankUnavailableError)(nil)
	_ error = (*ContainerRuntimeNotAvailableError)(nil)
	_ error = (*ContainerStartError)(nil)
	_ error = (*ContainerStopError)(nil)
	_ error = (*ContainerNotFoundError)(nil)
	_ error = (*ContainerImagePullError)(nil)
	_ error = (*ContainerInteractiveStartError)(nil)
	_ error = (*InputValidationError)(nil)
	_ error = (*CommandError)(nil)
	_ error = (*TrustLevelViolationError)(nil)

	_ *container.ImageNotPinnedError               = (*ImageNotPinnedError)(nil)
	_ *container.ImageDigestMismatchError          = (*ImageDigestMismatchError)(nil)
	_ *container.ImageDigestUnresolvedError        = (*ImageDigestUnresolvedError)(nil)
	_ *container.ContainerImageDigestMismatchError = (*ContainerImageDigestMismatchError)(nil)
	_ *container.AttestationUnavailableError       = (*AttestationUnavailableError)(nil)
	_ *container.HostAppraisalError                = (*HostAppraisalError)(nil)
	_ *container.ContainerMeasurementError         = (*ContainerMeasurementError)(nil)
	_ *container.ContainerQuoteError               = (*ContainerQuoteError)(nil)
	_ *pkgorch.InputValidationError                = (*InputValidationError)(nil)
	_ *execruntime.CommandError                    = (*CommandError)(nil)
)

// go-xkms types named by HostTPM.
var (
	_ xkmssdk.Quote   = TPMQuote{}
	_ xkmssdk.PCRBank = PCRBank{}
	_ xkmssdk.PCR     = PCR{}
)
