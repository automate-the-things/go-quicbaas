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
	"bytes"
	"context"
	"crypto/x509"
	"strconv"
	"strings"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// =============================================================================
// Tier 1 / Tier 2 — Host TPM Attestation and Measured Launch
// =============================================================================
//
// Tier 1 asks the host TPM for a quote over a chosen PCR set and checks the
// quoted values against the golden set on the spec. A host whose firmware,
// bootloader or kernel changed produces different PCRs and is refused before
// an agent is scheduled onto it.
//
// Tier 2 adds measured launch: immediately before the container starts, the
// image and configuration digest are extended into an application PCR, and
// that PCR is included in the quote. The quote then proves not just that the
// host booted correctly, but that THIS configuration was the thing launched
// on it — a property no post-hoc inspection of the running container can
// establish.
//
// Both tiers compose the go-xkms SDK's TPM (xkmssdk.TPM2: Quote / ReadPCRs /
// ExtendPCR). Nothing
// here reimplements a TPM primitive.

// MeasurementPCRDefault is the PCR index used for measured launch when a spec
// does not name one. PCR 23 is the TCG PC Client application-support
// register: it is resettable, is not consumed by firmware or the bootloader,
// and is left at its reset value by provisioning. PCR 16, the "debug"
// register, carries the provisioned platform measurement, so a launch log
// anchored on it would start from a nonzero register and be refused
// (ErrMeasurementRegisterNotReset).
const MeasurementPCRDefault = 23

// HostTPM is the narrow TPM capability the attesting container runtime needs.
//
// It is satisfied as-is by go-xkms *tpm2.TPM2 and by anything else that
// implements xkms's TrustedPlatformModule (including its software simulator),
// so no adapter type exists between quicbaas and xkms. Declaring the narrow
// interface rather than depending on the full TrustedPlatformModule keeps the
// runtime mockable and states exactly which primitives the trust tiers
// rest on.
type HostTPM interface {
	// Quote produces a TPM 2.0 quote over the supplied PCR indices, bound
	// to nonce as qualifying data.
	Quote(pcrs []uint, nonce []byte) (xkmssdk.Quote, error)

	// ReadPCRs reads the current value of the supplied PCR indices across
	// the TPM's active banks.
	ReadPCRs(pcrList []uint) ([]xkmssdk.PCRBank, error)

	// ExtendPCR hashes data with hashAlg and extends the result into the
	// PCR at pcrIndex.
	ExtendPCR(pcrIndex int, hashAlg string, data []byte) error

	// IAKCertificate returns the certificate of the attestation key that
	// signs Quote. The Verifier checks it chains to an ak-root endorsement.
	IAKCertificate() (*x509.Certificate, error)

	// IAKAttributes returns the attributes of the attestation key that
	// signs Quote. Its TPM hash algorithm names the PCR bank Quote covers.
	IAKAttributes() (*xkmssdk.KeyAttributes, error)
}

// The go-xkms SDK's TPM (xkmssdk.TPM2) is the production quote producer; HostTPM is the subset of it
// the attesting runtime drives.
var _ HostTPM = (*xkmssdk.TPM2)(nil)

// AttestingContainerRuntime is the trusted-computing seam: a ContainerRuntime
// that can additionally prove, to a remote verifier, what it launched and
// where.
//
// The interface is deliberately an EMBEDDING of ContainerRuntime rather than
// three extra methods bolted onto it. Run and RunInteractive of an attesting
// runtime refuse to start a container on a host the Verifier does not
// verify; Attest produces the evidence for a remote verifier. A runtime
// either can attest or cannot, and callers should be able to tell which by a
// type assertion:
//
//	if attester, ok := runtime.(AttestingContainerRuntime); ok {
//	        evidence, err := attester.Attest(ctx, spec, containerID)
//	}
//
// go-trusted-platform supplies a fleet-grade implementation of this interface
// (device registry, scheduled re-attestation, quarantine); TPMAttestingRuntime
// below is the standalone one, and it is complete on its own — quicbaas has no
// dependency on go-trusted-platform.
type AttestingContainerRuntime interface {
	ContainerRuntime

	// TrustCapabilities reports which trust tiers this runtime can
	// actually satisfy on this host, so a scheduler can resolve a
	// TrustLevel before it commits to a target.
	TrustCapabilities() TrustCapabilities

	// Attest produces attestation evidence for a container launched from
	// spec. The Verifier appraises the host quote against the reference
	// values spec.ReferenceValues names and, for
	// a measured launch, that the measurement PCR carries the expected
	// launch measurement. containerID may be empty when attesting a host
	// before scheduling anything onto it.
	Attest(ctx context.Context, spec *ContainerSpec, containerID string) (*ContainerAttestation, error)
}

// ContainerAttestation is the evidence produced by Attest. It is a
// self-contained record: a remote verifier needs the quote, the nonce it was
// bound to, the PCR values, and the identity of what was launched, and all
// four are here.
type ContainerAttestation struct {
	// ContainerID identifies the attested container. Empty when a host was
	// attested without a container.
	ContainerID string `json:"container_id,omitempty"`

	// Image is the pinned image reference the container was launched from.
	Image string `json:"image"`

	// ImageDigest is the immutable content digest of that image.
	ImageDigest string `json:"image_digest"`

	// ConfigDigest is the deterministic digest of the launch configuration
	// (see ContainerConfigDigest).
	ConfigDigest string `json:"config_digest"`

	// TrustLabel echoes the operator-assigned workload identity.
	TrustLabel string `json:"trust_label,omitempty"`

	// TrustLevel is the tier this evidence satisfies.
	TrustLevel TrustLevel `json:"trust_level"`

	// Nonce is the qualifying data the quote is bound to. A verifier that
	// supplied the nonce checks it here to establish freshness.
	Nonce []byte `json:"nonce"`

	// Quoted is the raw TPMS_ATTEST structure produced by the TPM.
	Quoted []byte `json:"quoted"`

	// Signature is the attestation key's signature over Quoted.
	Signature []byte `json:"signature"`

	// PCRs holds the quoted PCR values keyed by index. Every value here has
	// been bound to Quoted: the digest of these values, recomputed in the
	// order the signed PCR selection names them, equals the pcrDigest inside
	// the signed body. Values that fail that check never reach a caller.
	PCRs map[uint32][]byte `json:"pcrs"`

	// PCRBank names the bank the quoted PCR values were read from. The bank
	// is dictated by the signed quote's PCR selection, not by the spec, so a
	// verifier does not have to guess which bank PCRs refers to. It may
	// differ from MeasurementBank when the host's attestation key uses a
	// different hash algorithm than the measured launch does.
	PCRBank string `json:"pcr_bank,omitempty"`

	// EventLog is the raw TCG measurement log, when the host exposes one.
	EventLog []byte `json:"event_log,omitempty"`

	// Measured reports whether the launch measurement was extended into
	// MeasurementPCR before the container started (Tier 2).
	Measured bool `json:"measured"`

	// MeasurementPCR is the PCR index carrying the launch measurement.
	MeasurementPCR int `json:"measurement_pcr,omitempty"`

	// MeasurementBank is the PCR bank the measurement was extended into.
	MeasurementBank string `json:"measurement_bank,omitempty"`

	// LaunchMeasurement is the exact byte string extended into
	// MeasurementPCR. A verifier replays it against the pre-launch PCR
	// value to confirm the measurement corresponds to this configuration.
	LaunchMeasurement []byte `json:"launch_measurement,omitempty"`

	// MeasurementLog is the node measurement log the Verifier replayed
	// against the quoted MeasurementPCR. Empty below the measured tier.
	MeasurementLog []MeasurementLogEntry `json:"measurement_log,omitempty"`

	// AttestedAt is when the quote was taken.
	AttestedAt time.Time `json:"attested_at"`
}

// LaunchMeasurement returns the byte string extended into the measurement PCR
// for a spec. It binds the pinned image digest, the deterministic
// configuration digest, the launch policy digest (LaunchPolicyDigest) and the
// operator trust label into one newline-free,
// field-separated record so a verifier can reconstruct it from the spec alone.
func LaunchMeasurement(spec *ContainerSpec) ([]byte, error) {
	policy, err := LaunchPolicyOf(spec)
	if err != nil {
		return nil, err
	}
	return LaunchMeasurementUnder(spec, policy)
}

// LaunchMeasurementUnder returns the launch measurement of spec run under
// policy. LaunchMeasurement uses the spec's own policy; a launch an
// allow-unsigned grant admitted runs under that policy plus the grant.
func LaunchMeasurementUnder(spec *ContainerSpec, policy LaunchPolicy) ([]byte, error) {
	configDigest, err := ContainerConfigDigest(spec)
	if err != nil {
		return nil, err
	}
	return launchMeasurementRecord(spec.ResolvedImageDigest(), configDigest, policy.Digest(), spec.TrustLabel), nil
}

// launchMeasurementRecord is the byte layout of a launch measurement: a
// version tag and the image, configuration and policy digests and the
// trust label, NUL-separated. LaunchMeasurementUnder builds it from a spec,
// and ReplayMeasurementLog rebuilds it from a log entry's fields.
func launchMeasurementRecord(imageDigest, configDigest, policyDigest, trustLabel string) []byte {
	var buf bytes.Buffer
	buf.WriteString("quicbaas-container-launch/v2")
	buf.WriteByte(0)
	buf.WriteString(imageDigest)
	buf.WriteByte(0)
	buf.WriteString(configDigest)
	buf.WriteByte(0)
	buf.WriteString(policyDigest)
	buf.WriteByte(0)
	buf.WriteString(trustLabel)
	return buf.Bytes()
}

// EffectiveMeasurementPCR returns the PCR index the spec's launch measurement
// is extended into, defaulting to MeasurementPCRDefault.
func (s *ContainerSpec) EffectiveMeasurementPCR() int {
	if s == nil || s.MeasurementPCR == 0 {
		return MeasurementPCRDefault
	}
	return s.MeasurementPCR
}

// PCRBankName maps the TPM algorithm ID carried in a signed PCR selection back
// to the bank name go-xkms reports from ReadPCRs. The mapping is derived from
// go-xkms rather than restated, so a bank added upstream needs no constant
// here.
func PCRBankName(algID uint16) (string, error) {
	for _, name := range supportedPCRBankNames {
		id, err := xkmssdk.ParsePCRBankAlgID(name)
		if err != nil {
			return "", err
		}
		if uint16(id) == algID {
			return name, nil
		}
	}
	return "", &PCRBankUnavailableError{Requested: "TPM algorithm 0x" + hexOrAbsent([]byte{byte(algID >> 8), byte(algID)})}
}

// =============================================================================
// Typed Attestation Errors
// =============================================================================

// AttestationUnavailableError indicates the attestation capability a trust
// tier requires is not present.
type AttestationUnavailableError struct {
	TrustLevel TrustLevel
	Reason     string
}

// Error implements the error interface.
func (e *AttestationUnavailableError) Error() string {
	return ErrAttestationUnavailable.Error() + " for trust level " +
		e.TrustLevel.String() + ": " + e.Reason
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *AttestationUnavailableError) Unwrap() error {
	return ErrAttestationUnavailable
}

// QuoteBindingError indicates the PCR values read from the TPM could not be
// tied to the signed quote body, so they are not evidence of anything. It
// covers an unparseable or non-quote TPMS_ATTEST, a quote that does not carry
// this attestation's nonce, and a selection that names a bank or a register
// the read did not supply.
type QuoteBindingError struct {
	Image  string
	Reason string
	Cause  error
}

// Error implements the error interface.
func (e *QuoteBindingError) Error() string {
	msg := ErrQuoteNotBound.Error() + ": " + e.Image + ": " + e.Reason
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the sentinel and the cause for errors.Is support.
func (e *QuoteBindingError) Unwrap() []error {
	if e.Cause == nil {
		return []error{ErrQuoteNotBound}
	}
	return []error{ErrQuoteNotBound, e.Cause}
}

// QuotedPCRDigestMismatchError indicates the PCR values the TPM reported do
// not reproduce the pcrDigest inside the signed quote. The signed evidence and
// the PCR read disagree about the state of the host, so neither may be
// trusted. Cause is go-xkms's evidence error naming the exact check that
// failed (set, register size or digest).
//
// It reports both ErrQuotedPCRDigestMismatch and ErrQuoteNotBound, so a caller
// can catch the specific failure or the whole class of unbound quotes.
type QuotedPCRDigestMismatchError struct {
	Image  string
	Bank   string
	Signed []byte
	Cause  error
}

// Error implements the error interface.
func (e *QuotedPCRDigestMismatchError) Error() string {
	msg := ErrQuotedPCRDigestMismatch.Error() + ": " + e.Image + ": the " + e.Bank +
		" PCR read does not reproduce the digest the signed quote commits to (" +
		hexOrAbsent(e.Signed) + ")"
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns both sentinels and the cause for errors.Is support.
func (e *QuotedPCRDigestMismatchError) Unwrap() []error {
	if e.Cause == nil {
		return []error{ErrQuotedPCRDigestMismatch, ErrQuoteNotBound}
	}
	return []error{ErrQuotedPCRDigestMismatch, ErrQuoteNotBound, e.Cause}
}

// PCRBankUnavailableError indicates the PCR bank a verification step requires
// is not one the TPM reported. It is returned instead of silently reading a
// different bank, which would yield measurements that are well-formed and
// meaningless.
type PCRBankUnavailableError struct {
	Requested string
	Available []string
}

// Error implements the error interface.
func (e *PCRBankUnavailableError) Error() string {
	msg := ErrPCRBankUnavailable.Error() + ": " + e.Requested
	if len(e.Available) > 0 {
		msg += " (the TPM reported: " + strings.Join(e.Available, ", ") + ")"
	} else {
		msg += " (the TPM reported no banks)"
	}
	return msg
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *PCRBankUnavailableError) Unwrap() error {
	return ErrPCRBankUnavailable
}

// ContainerMeasurementError indicates the measured-launch PCR extension
// failed, so the container was not started.
type ContainerMeasurementError struct {
	Image string
	PCR   int
	Bank  string
	Cause error
}

// Error implements the error interface.
func (e *ContainerMeasurementError) Error() string {
	msg := ErrMeasurementFailed.Error() + ": " + e.Image +
		" PCR " + strconv.Itoa(e.PCR) + " (" + e.Bank + ")"
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the sentinel and the cause for errors.Is support.
func (e *ContainerMeasurementError) Unwrap() []error {
	if e.Cause == nil {
		return []error{ErrMeasurementFailed}
	}
	return []error{ErrMeasurementFailed, e.Cause}
}

// ContainerQuoteError indicates the host TPM refused or failed to produce a
// quote.
type ContainerQuoteError struct {
	Image string
	Cause error
}

// Error implements the error interface.
func (e *ContainerQuoteError) Error() string {
	msg := ErrQuoteFailed.Error() + ": " + e.Image
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the sentinel and the cause for errors.Is support.
func (e *ContainerQuoteError) Unwrap() []error {
	if e.Cause == nil {
		return []error{ErrQuoteFailed}
	}
	return []error{ErrQuoteFailed, e.Cause}
}

// LaunchTrustFloorError reports a launch whose requested trust level is
// below the runtime's trust floor (WithMinimumTrustLevel). The launch is
// refused before the TPM is extended or the base runtime is called.
type LaunchTrustFloorError struct {
	Requested TrustLevel
	Floor     TrustLevel
}

// Error names the requested level and the floor it falls below.
func (e *LaunchTrustFloorError) Error() string {
	return "launch trust level " + e.Requested.String() + " is below the runtime's trust floor " + e.Floor.String()
}

// hexOrAbsent renders a PCR digest for an error message, distinguishing an
// empty digest from an absent one.
func hexOrAbsent(b []byte) string {
	if len(b) == 0 {
		return "<absent>"
	}
	const hexDigits = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, c := range b {
		out = append(out, hexDigits[c>>4], hexDigits[c&0x0f])
	}
	return string(out)
}
