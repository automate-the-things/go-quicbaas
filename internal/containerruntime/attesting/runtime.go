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
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/jeremyhahn/go-xkms/sdk/go/evidence"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// attestationNonceBytes is the size of the qualifying-data nonce sent with a
// quote. Twenty bytes matches the smallest TPM digest size and is ample to
// make quote replay infeasible.
const attestationNonceBytes = 20

// TPMAttestingRuntime is the standalone Tier 1 / Tier 2 container runtime. It
// delegates every container operation to a base runtime (normally
// ExecContainerRuntime, which supplies Tier 0) and adds host attestation and
// measured launch on top by composing the go-xkms SDK's TPM.
//
// It is the reference implementation of AttestingContainerRuntime and requires
// nothing from go-trusted-platform.
type TPMAttestingRuntime struct {
	// ContainerRuntime is the embedded base runtime. Every verb except Run,
	// RunInteractive and Remove is promoted from it unchanged.
	container.ContainerRuntime

	tpm       container.HostTPM
	appraiser container.HostAppraiser
	logger    interfaces.Logger

	// log is the node measurement log: one entry per measured launch,
	// recorded in the same step as the PCR extend.
	log *MeasurementLog

	// images verifies a measured launch's image signature; unsigned may
	// grant an unsigned image a measured launch. Either may be nil, which
	// refuses the launches it would have admitted (default deny).
	images   container.ImageVerifier
	unsigned container.UnsignedImagePolicy
	// provenance checks a signed image's software-factory provenance.
	provenance container.ProvenanceVerifier
	manifest   container.ClusterManifest
	// minLevel is the node's trust floor (WithMinimumTrustLevel); a launch below it is refused.
	minLevel container.TrustLevel

	// logStore persists the node measurement log (WithMeasurementLogStore);
	// nil keeps it in memory only. logRestore guards the one restore of the
	// stored log; logSave orders the saves.
	logStore   container.MeasurementLogStore
	logRestore sync.Mutex
	logLoaded  bool
	logSave    sync.Mutex

	// launched maps the ID of each container this runtime started with a
	// measured launch to the hex Chain of its launch's log entry and the
	// tenant that launched it, so Attest finds the launch though an attest
	// request carries only the image and trust metadata, and attests it to
	// that tenant only. With a logStore it is persisted with the log and
	// restored with it on the same boot; Remove forgets an ID. bindSave
	// orders the saves.
	launchedMu sync.Mutex
	launched   map[string]launchBinding
	bindSave   sync.Mutex
}

// MeasurementLog returns the node measurement log of this runtime.
func (r *TPMAttestingRuntime) MeasurementLog() *MeasurementLog {
	return r.log
}

// Compile-time interface check.
var _ container.AttestingContainerRuntime = (*TPMAttestingRuntime)(nil)

// NewTPMAttestingRuntime wraps base with TPM-backed attestation.
//
// base supplies Tier 0 (digest pinning); tpm supplies the evidence for Tiers 1
// and 2; appraiser (service.NewHostAppraiser) is the Verifier that judges it
// against signed reference values. All are required — an attesting runtime
// with no TPM or no appraiser would silently degrade to Tier 0 while
// advertising more, which is exactly the failure mode deny-by-default exists
// to prevent.
func NewTPMAttestingRuntime(base container.ContainerRuntime, tpm container.HostTPM, appraiser container.HostAppraiser, logger interfaces.Logger, opts ...TPMAttestingOption) (*TPMAttestingRuntime, error) {
	if base == nil {
		return nil, &container.InputValidationError{Field: "base", Message: "cannot be nil"}
	}
	if tpm == nil {
		return nil, &container.InputValidationError{Field: "tpm", Message: "cannot be nil"}
	}
	if appraiser == nil {
		return nil, &container.InputValidationError{Field: "appraiser", Message: "cannot be nil"}
	}
	if logger == nil {
		return nil, &container.InputValidationError{Field: "logger", Message: "cannot be nil"}
	}
	r := &TPMAttestingRuntime{ContainerRuntime: base, tpm: tpm, appraiser: appraiser, logger: logger, log: NewMeasurementLog()}
	for _, opt := range opts {
		opt(r)
	}
	return r, nil
}

// TrustCapabilities reports the tiers this runtime can satisfy. Digest
// pinning comes from the base runtime and is always available; the TPM tiers
// are available because a TPM is required at construction.
func (r *TPMAttestingRuntime) TrustCapabilities() container.TrustCapabilities {
	return container.TrustCapabilities{
		DigestPinning:  true,
		HostTPM:        true,
		MeasuredLaunch: true,
	}
}

// Run performs a measured launch when the spec asks for one, appraises the
// host when the spec requires a host TPM, then delegates to the base
// runtime. The measurement is extended BEFORE the container starts: a
// measurement taken afterwards would not be a measured launch, it would be
// an assertion that something already running was approved.
//
// The order is admission, then the extend and its log entry, then the host
// appraisal, then the start. The appraisal comes after the extend so the
// quote covers this launch and the log replays to it. A container starts
// only on a host the Verifier verifies; a launch refused at the appraisal
// stays in the log and the PCR, because it was measured and refused, and
// the log must keep matching the PCR.
func (r *TPMAttestingRuntime) Run(ctx context.Context, spec *container.ContainerSpec) (string, error) {
	entry, err := r.prepareLaunch(ctx, spec)
	if err != nil {
		return "", err
	}
	// Values are read only once the launch, with its references, is
	// measured: none enters the measurement, and one that does not resolve
	// starts nothing.
	launch, err := container.ResolveContainerConfig(ctx, spec)
	if err != nil {
		return "", err
	}
	id, err := r.ContainerRuntime.Run(ctx, launch)
	if err == nil {
		r.rememberLaunch(ctx, id, entry)
	}
	return id, err
}

// ResolvesConfigAfterMeasure reports that the measured launch resolves a
// spec's ConfigRefs itself, after it measures the launch
// (ConfigResolvingRuntime).
func (r *TPMAttestingRuntime) ResolvesConfigAfterMeasure() bool { return true }

// rememberLaunch binds a measured container, by its container ID, to the
// Chain of the exact log entry its launch recorded. The entry fixes the
// image signature and any allow-unsigned grant the launch ran under, which
// the config digest does not. A nil entry (no measured launch) records
// nothing.
func (r *TPMAttestingRuntime) rememberLaunch(ctx context.Context, containerID string, entry *container.MeasurementLogEntry) {
	if containerID == "" || entry == nil || entry.Chain == "" {
		return
	}
	r.launchedMu.Lock()
	if r.launched == nil {
		r.launched = make(map[string]launchBinding)
	}
	r.launched[containerID] = launchBinding{Chain: entry.Chain, Tenant: launchTenant(ctx)}
	r.launchedMu.Unlock()
	// The container is running: a failed save does not stop it. It fails
	// safe, as after a restart the container has no binding and its
	// attestation is refused.
	if err := r.saveLaunchBindings(ctx); err != nil {
		r.logger.Warnf("measured launch: container %s: %v; after a restart its attestation is refused", containerID, err)
	}
}

// launchedConfig returns the Chain of the log entry the container's
// measured launch recorded, if this runtime launched it measured. A binding
// restored from an older store holds a config digest, which matches no
// Chain, so Attest refuses it.
func (r *TPMAttestingRuntime) launchedConfig(containerID string) (launchBinding, bool) {
	if containerID == "" {
		return launchBinding{}, false
	}
	r.launchedMu.Lock()
	defer r.launchedMu.Unlock()
	binding, ok := r.launched[containerID]
	return binding, ok
}

// Remove removes the container through the base runtime and, on success,
// forgets the configuration it was launched with.
func (r *TPMAttestingRuntime) Remove(ctx context.Context, containerID string) error {
	// Restore first, so the stored bindings are not re-adopted after this
	// container's is forgotten.
	if err := r.restoreMeasurementLog(ctx); err != nil {
		r.logger.Warnf("measured launch: remove %s: %v", containerID, err)
	}
	if err := r.ContainerRuntime.Remove(ctx, containerID); err != nil {
		return err
	}
	r.forgetLaunch(ctx, containerID, "")
	return nil
}

// forgetLaunch drops the launch binding of containerID and saves the
// bindings when one was dropped. A nonempty chain forgets the binding only
// while it is still that launch's, so the late exit of an earlier container
// does not drop the binding of a later launch reusing its name.
func (r *TPMAttestingRuntime) forgetLaunch(ctx context.Context, containerID, chain string) {
	if containerID == "" {
		return
	}
	r.launchedMu.Lock()
	binding, bound := r.launched[containerID]
	if bound && chain != "" && binding.Chain != chain {
		bound = false
	}
	if bound {
		delete(r.launched, containerID)
	}
	r.launchedMu.Unlock()
	if bound {
		if err := r.saveLaunchBindings(ctx); err != nil {
			r.logger.Warnf("measured launch: forget %s: %v", containerID, err)
		}
	}
}

// RunInteractive performs a measured launch when the spec asks for one,
// appraises the host when the spec requires a host TPM, then delegates to
// the base runtime, in the same order as Run.
func (r *TPMAttestingRuntime) RunInteractive(ctx context.Context, spec *container.ContainerSpec) (*container.InteractiveProcess, error) {
	entry, err := r.prepareLaunch(ctx, spec)
	if err != nil {
		return nil, err
	}
	launch, err := container.ResolveContainerConfig(ctx, spec)
	if err != nil {
		return nil, err
	}
	p, err := r.ContainerRuntime.RunInteractive(ctx, launch)
	if err == nil && p != nil {
		r.rememberLaunch(ctx, p.ContainerID, entry)
		r.endBindingWithProcess(ctx, p, entry)
	}
	return p, err
}

// endBindingWithProcess forgets the launch binding of an interactive
// container when it ends. An interactive container runs with --rm, so a
// normal exit removes it without Remove; its name can then be reused by
// another launch, which must not inherit this launch's measured identity.
// Wait returning, or the owner's Cleanup at teardown, ends the binding.
func (r *TPMAttestingRuntime) endBindingWithProcess(ctx context.Context, p *container.InteractiveProcess, entry *container.MeasurementLogEntry) {
	if entry == nil || entry.Chain == "" || p.ContainerID == "" {
		return
	}
	containerID, chain := p.ContainerID, entry.Chain
	saveCtx := context.WithoutCancel(ctx)
	var once sync.Once
	forget := func() {
		once.Do(func() { r.forgetLaunch(saveCtx, containerID, chain) })
	}
	if wait := p.Wait; wait != nil {
		p.Wait = func(waitCtx context.Context) container.ContainerExit {
			exit := wait(waitCtx)
			forget()
			return exit
		}
	}
	cleanup := p.Cleanup
	p.Cleanup = func() {
		forget()
		if cleanup != nil {
			cleanup()
		}
	}
}

// prepareLaunch measures the launch and, for a spec that requires a host
// TPM, refuses it unless the Verifier verifies the host.
func (r *TPMAttestingRuntime) prepareLaunch(ctx context.Context, spec *container.ContainerSpec) (*container.MeasurementLogEntry, error) {
	entry, err := r.measureLaunch(ctx, spec)
	if err != nil {
		return nil, err
	}
	if !spec.TrustLevel.RequiresHostTPM() {
		return entry, nil
	}
	if _, err := r.appraiseHostFor(ctx, spec); err != nil {
		return nil, err
	}
	return entry, nil
}

// measureLaunch extends the launch measurement into the spec's measurement
// PCR and records it in the node measurement log; a failed extend records
// nothing and the launch is refused. A launch below the runtime's trust
// floor (WithMinimumTrustLevel) is refused with a LaunchTrustFloorError
// before the TPM is touched, never run unmeasured. Without a floor it is a
// no-op below TrustLevelMeasured, so Tier 0 and Tier 1 launches leave the
// TPM untouched. It returns the recorded log entry, or nil when the launch
// is not measured.
func (r *TPMAttestingRuntime) measureLaunch(ctx context.Context, spec *container.ContainerSpec) (*container.MeasurementLogEntry, error) {
	if spec == nil {
		return nil, &container.InputValidationError{Field: "spec", Message: "cannot be nil"}
	}
	// The spec's configuration references are checked and measured as
	// references; Run and RunInteractive resolve them after this returns.
	if err := spec.ValidateMeasured(); err != nil {
		return nil, err
	}
	if r.minLevel != container.TrustLevelDefault && spec.TrustLevel < r.minLevel {
		return nil, &container.LaunchTrustFloorError{Requested: spec.TrustLevel, Floor: r.minLevel}
	}
	if !spec.TrustLevel.RequiresMeasuredLaunch() {
		// A value is read only after its launch is measured: a spec whose
		// launch is not measured gets none.
		if len(spec.ConfigRefs) > 0 {
			return nil, fmt.Errorf("%w: %d reference(s) on a launch that is not measured", container.ErrConfigUnresolved, len(spec.ConfigRefs))
		}
		return nil, nil
	}

	policy, err := r.admitImage(ctx, spec)
	if err != nil {
		return nil, err
	}
	measurement, err := container.LaunchMeasurementUnder(spec, policy)
	if err != nil {
		return nil, err
	}
	pcr := spec.EffectiveMeasurementPCR()
	bank := spec.EffectiveMeasurementBank()
	// The signed reference values approve the configuration before the
	// extend: an extend cannot be undone, and a refused entry on the
	// register would fail every later appraisal of it. For the same reason
	// a measurement bank the attestation key does not quote is refused
	// before the extend. The post-extend quote and replay appraisal still
	// runs.
	if spec.TrustLevel.RequiresHostTPM() {
		quoteBank, quoteBankName, err := r.quoteBankNamed(spec.Image)
		if err != nil {
			return nil, &container.ContainerMeasurementError{Image: spec.Image, PCR: pcr, Bank: bank, Cause: err}
		}
		if quoteBankName != bank {
			return nil, &container.ContainerMeasurementError{Image: spec.Image, PCR: pcr, Bank: bank,
				Cause: &container.PCRBankUnavailableError{Requested: bank, Available: []string{quoteBankName}}}
		}
		if approver, ok := r.appraiser.(container.LaunchApprover); ok {
			if err := approver.ApproveLaunch(ctx, spec.ReferenceValues, pcr, quoteBank, measurement); err != nil {
				return nil, &container.ContainerMeasurementError{Image: spec.Image, PCR: pcr, Bank: bank, Cause: err}
			}
		}
	}

	configDigest, err := container.ContainerConfigDigest(spec)
	if err != nil {
		return nil, err
	}
	policyDigest := policy.Digest()

	entry := container.MeasurementLogEntry{
		Image:         spec.Image,
		ImageDigest:   spec.ResolvedImageDigest(),
		ConfigDigest:  configDigest,
		PolicyDigest:  policyDigest,
		TrustLabel:    spec.TrustLabel,
		AllowUnsigned: policy.AllowUnsigned,
		PCR:           pcr,
		Bank:          bank,
		Measurement:   measurement,
	}
	readBase := func() ([]byte, error) { return r.readRegister(pcr, bank) }
	if err := r.restoreMeasurementLog(ctx); err != nil {
		return nil, &container.ContainerMeasurementError{Image: spec.Image, PCR: pcr, Bank: bank, Cause: err}
	}
	recorded, err := r.log.record(entry, readBase, func() error {
		return r.tpm.ExtendPCR(pcr, bank, measurement)
	})
	if err != nil {
		return nil, &container.ContainerMeasurementError{
			Image: spec.Image,
			PCR:   pcr,
			Bank:  bank,
			Cause: err,
		}
	}
	if err := r.saveMeasurementLog(ctx); err != nil {
		// The PCR is extended and the in-memory log holds the entry, so
		// the evidence still replays; the stored log is behind the PCR
		// until the next save and is dropped by a restore that finds it
		// no longer replays. The container is not started.
		return nil, &container.ContainerMeasurementError{Image: spec.Image, PCR: pcr, Bank: bank, Cause: err}
	}

	r.logger.Infof("measured launch: extended PCR %d (%s) for %s",
		pcr, bank, spec.PinnedImageReference())
	return &recorded, nil
}

// Attest produces attestation evidence for a container launched from spec.
//
// It quotes the PCRs the reference values named by spec.ReferenceValues cover
// and — for a measured launch — the measurement PCR, binds the PCR read to the
// signed quote body (see bindQuotedPCRs), and only then hands the bound
// evidence, with the attestation key's certificate, to the Verifier
// (HostAppraiser). Anything short of a verified appraisal is a
// HostAppraisalError: the host is not in the state the operator approved and
// the agent must not be trusted on it.
//
// The appraisal is deliberately downstream of the binding. A comparison
// against a bare TPM2_PCR_Read proves nothing — the read is unauthenticated
// and a PCR can be extended between the quote and the read — so a read that
// does not reproduce the signed pcrDigest is rejected as
// QuotedPCRDigestMismatchError before the Verifier is asked anything.
func (r *TPMAttestingRuntime) Attest(ctx context.Context, spec *container.ContainerSpec, containerID string) (*container.ContainerAttestation, error) {
	if spec == nil {
		return nil, &container.InputValidationError{Field: "spec", Message: "cannot be nil"}
	}
	// An attestation covers the references the launch measured and resolves
	// none, so it needs no resolver.
	if err := container.ValidateConfigRefShapes(spec); err != nil {
		return nil, err
	}
	if err := spec.ValidateLaunch(); err != nil {
		return nil, err
	}
	// A restarted node agent's evidence carries the log it measured before
	// the restart.
	if err := r.restoreMeasurementLog(ctx); err != nil {
		return nil, err
	}
	if !spec.TrustLevel.RequiresHostTPM() {
		return nil, &container.AttestationUnavailableError{
			TrustLevel: spec.TrustLevel,
			Reason:     "trust level does not request host attestation",
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	configDigest, err := container.ContainerConfigDigest(spec)
	if err != nil {
		return nil, err
	}
	// A container this runtime launched is attested with the exact log
	// entry its launch recorded: an attest request carries only the image
	// and trust metadata, not the command, environment, mounts or limits,
	// and the config digest does not cover the image signature or an
	// allow-unsigned grant. The image digest and trust label still come
	// from the request, so a request naming another image or label finds
	// no launch. With a log store the binding is restored with the log, so
	// a container launched before a same-boot restart keeps it. A nonempty
	// container ID with no binding (never launched measured by this
	// runtime, removed, or its binding lost) is refused: the log is not
	// searched on the request's configuration for it, so an invented ID
	// cannot borrow another container's launch. An empty ID attests the
	// request's own image and configuration against the log, naming no
	// container.
	// A binding is attested only to the tenant that launched the container
	// (or the system tenant): another tenant naming the container ID is
	// refused before any appraisal, so it learns nothing of the launch.
	binding, hasBinding := r.launchedConfig(containerID)
	chain := binding.Chain
	if !hasBinding && containerID != "" && spec.TrustLevel.RequiresMeasuredLaunch() {
		return nil, &container.AttestationUnavailableError{
			TrustLevel: spec.TrustLevel,
			Reason:     "container was not launched measured by this node",
		}
	}
	if hasBinding {
		if caller := launchTenant(ctx); caller != tenantctx.SystemTenantID && caller != binding.Tenant {
			return nil, &container.AttestationUnavailableError{
				TrustLevel: spec.TrustLevel,
				Reason:     "container was not launched measured by this node",
			}
		}
		// A binding names a container, not a launch: once that container
		// has exited (an interactive one is removed on exit) the name can be
		// reused, so a container that is not running is not attested.
		if running, err := r.IsRunning(ctx, containerID); err != nil || !running {
			return nil, &container.AttestationUnavailableError{
				TrustLevel: spec.TrustLevel,
				Reason:     "the measured container is not running",
			}
		}
	}

	host, err := r.appraiseHostFor(ctx, spec)
	if err != nil {
		return nil, err
	}
	measured := host.measured
	nonce, quote, bound, launchLog := host.nonce, host.quote, host.bound, host.launchLog

	var recorded *container.MeasurementLogEntry
	if hasBinding {
		recorded = boundLaunch(launchLog, spec, chain)
		if recorded == nil {
			return nil, &container.AttestationUnavailableError{
				TrustLevel: spec.TrustLevel,
				Reason:     "the container's launch entry is not in the node measurement log or does not match the request",
			}
		}
		configDigest = recorded.ConfigDigest
	}

	attestation := &container.ContainerAttestation{
		ContainerID:     containerID,
		Image:           spec.PinnedImageReference(),
		ImageDigest:     spec.ResolvedImageDigest(),
		ConfigDigest:    configDigest,
		TrustLabel:      spec.TrustLabel,
		TrustLevel:      spec.TrustLevel,
		Nonce:           nonce,
		Quoted:          quote.Quoted,
		Signature:       quote.Signature,
		PCRs:            bound.values,
		PCRBank:         bound.bank,
		EventLog:        quote.EventLog,
		Measured:        measured,
		MeasurementBank: spec.EffectiveMeasurementBank(),
		AttestedAt:      time.Now().UTC(),
	}

	if measured {
		// The reported measurement is the one this node recorded and
		// extended, not one rebuilt from the spec: the spec does not carry
		// the policy the launch was admitted under (an allow-unsigned
		// grant), so a rebuilt measurement can differ from the log and PCR.
		if recorded == nil {
			recorded = recordedLaunch(launchLog, spec, configDigest)
		}
		if recorded == nil {
			return nil, &container.AttestationUnavailableError{
				TrustLevel: spec.TrustLevel,
				Reason:     "no measured launch of this image and configuration is in the node measurement log",
			}
		}
		attestation.MeasurementPCR = spec.EffectiveMeasurementPCR()
		attestation.LaunchMeasurement = bytes.Clone(recorded.Measurement)
		attestation.MeasurementLog = launchLog
	}

	return attestation, nil
}

// boundLaunch returns the launch entry in entries whose Chain is chain, or
// nil when there is none or when its kind, register, image digest or trust
// label differ from spec's.
func boundLaunch(entries []container.MeasurementLogEntry, spec *container.ContainerSpec, chain string) *container.MeasurementLogEntry {
	for i := range entries {
		e := &entries[i]
		if e.Chain != chain {
			continue
		}
		if e.Kind != container.MeasurementLogLaunch || e.PCR != spec.EffectiveMeasurementPCR() ||
			e.Bank != spec.EffectiveMeasurementBank() || e.ImageDigest != spec.ResolvedImageDigest() ||
			e.TrustLabel != spec.TrustLabel {
			return nil
		}
		return e
	}
	return nil
}

// recordedLaunch returns the newest launch entry in entries for spec's
// measurement register whose image digest, configuration digest and trust
// label are spec's, or nil when spec was not launched measured on this node.
// It serves only an attest request naming no container; a named container
// is attested with its bound entry (boundLaunch).
func recordedLaunch(entries []container.MeasurementLogEntry, spec *container.ContainerSpec, configDigest string) *container.MeasurementLogEntry {
	pcr := spec.EffectiveMeasurementPCR()
	bank := spec.EffectiveMeasurementBank()
	imageDigest := spec.ResolvedImageDigest()
	for i := len(entries) - 1; i >= 0; i-- {
		e := &entries[i]
		if e.Kind == container.MeasurementLogLaunch && e.PCR == pcr && e.Bank == bank &&
			e.ImageDigest == imageDigest && e.ConfigDigest == configDigest && e.TrustLabel == spec.TrustLabel {
			return e
		}
	}
	return nil
}

// hostEvidence is a quote of the host's PCRs, bound to its PCR read and
// verified by the Verifier.
type hostEvidence struct {
	measured  bool
	nonce     []byte
	quote     xkmssdk.Quote
	bound     *boundPCRs
	launchLog []container.MeasurementLogEntry
}

// appraiseHostFor quotes the PCRs spec's reference values cover (and the
// measurement PCR for a measured launch), binds the PCR read to the signed
// quote, and has the Verifier appraise the bound evidence with the node
// measurement log. Anything short of a verified appraisal is an error.
func (r *TPMAttestingRuntime) appraiseHostFor(ctx context.Context, spec *container.ContainerSpec) (*hostEvidence, error) {
	bank, err := r.quoteBank(spec.Image)
	if err != nil {
		return nil, err
	}
	reference, err := r.appraiser.ReferencePCRs(ctx, spec.ReferenceValues, bank)
	if err != nil {
		return nil, err
	}

	measured := spec.TrustLevel.RequiresMeasuredLaunch()
	pcrIndices := quotePCRIndices(reference, spec, measured)

	nonce := make([]byte, attestationNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return nil, &container.ContainerQuoteError{Image: spec.Image, Cause: err}
	}

	// The quote, the PCR read and the node measurement log are captured
	// together under the log's lock, which a launch holds across its
	// register read, extend and append: a concurrent launch lands wholly
	// before or wholly after the capture, so an honest host's evidence
	// always replays. Only a measured launch's evidence carries the log.
	var (
		quote     xkmssdk.Quote
		banks     []xkmssdk.PCRBank
		launchLog []container.MeasurementLogEntry
	)
	err = r.log.snapshot(func(entries []container.MeasurementLogEntry) error {
		var err error
		if quote, err = r.tpm.Quote(pcrIndices, nonce); err != nil {
			return &container.ContainerQuoteError{Image: spec.Image, Cause: err}
		}
		if banks, err = r.tpm.ReadPCRs(pcrIndices); err != nil {
			return &container.ContainerQuoteError{Image: spec.Image, Cause: err}
		}
		if measured {
			launchLog = entries
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// The PCR values come from an unsigned read; the quote signs only a
	// digest over them. Bind the two before either is believed.
	bound, err := bindQuotedPCRs(spec.Image, quote.Quoted, nonce, banks)
	if err != nil {
		return nil, err
	}

	if err := r.appraise(ctx, spec, nonce, quote, bound, launchLog); err != nil {
		return nil, err
	}
	return &hostEvidence{measured: measured, nonce: nonce, quote: quote, bound: bound, launchLog: launchLog}, nil
}

// quotePCRIndices returns the sorted, de-duplicated set of PCR indices to
// quote: every index the reference values cover, plus the measurement PCR for
// a measured launch.
func quotePCRIndices(reference []uint32, spec *container.ContainerSpec, measured bool) []uint {
	seen := make(map[uint]struct{}, len(reference)+1)
	for _, index := range reference {
		seen[uint(index)] = struct{}{}
	}
	if measured {
		seen[uint(spec.EffectiveMeasurementPCR())] = struct{}{}
	}

	indices := make([]uint, 0, len(seen))
	for index := range seen {
		indices = append(indices, index)
	}
	// Sorting keeps the quote's PCR selection deterministic, which matters
	// because the selection is part of the signed TPMS_ATTEST structure.
	sort.Slice(indices, func(i, j int) bool { return indices[i] < indices[j] })
	return indices
}

// appraise hands the bound evidence to the Verifier and turns anything short
// of a verified appraisal into a HostAppraisalError.
func (r *TPMAttestingRuntime) appraise(ctx context.Context, spec *container.ContainerSpec, nonce []byte, quote xkmssdk.Quote, bound *boundPCRs, launchLog []container.MeasurementLogEntry) error {
	akCert, err := r.tpm.IAKCertificate()
	if err != nil {
		return &container.ContainerQuoteError{Image: spec.Image, Cause: err}
	}
	appraisal, err := r.appraiser.AppraiseHost(ctx, &container.HostEvidence{
		PCRBank:         bound.bank,
		LaunchLog:       launchLog,
		ReferenceValues: spec.ReferenceValues,
		AKCertificate:   akCert,
		Nonce:           nonce,
		Quoted:          quote.Quoted,
		Signature:       quote.Signature,
		PCRs:            bound.values,
		EventLog:        quote.EventLog,
		LaunchPCRs:      []uint32{uint32(spec.EffectiveMeasurementPCR())},
	})
	if err != nil {
		return err
	}
	if appraisal != nil && appraisal.Verified {
		return nil
	}
	appraisalErr := &container.HostAppraisalError{Image: spec.Image, ReferenceValues: spec.ReferenceValues}
	if appraisal != nil {
		appraisalErr.CryptographicFailure = appraisal.CryptographicFailure
		appraisalErr.Failures = appraisal.Failures
	}
	return appraisalErr
}

// =============================================================================
// Binding the PCR read to the signed quote
// =============================================================================
//
// A TPM2_Quote signs a TPMS_ATTEST structure whose TPMS_QUOTE_INFO carries the
// PCR selection and one pcrDigest — H(PCR[i1] || PCR[i2] || …) over the
// selected registers in selection order. It does NOT carry the individual PCR
// values, so those must come from a separate, unsigned TPM2_PCR_Read.
//
// Comparing golden values against that read alone establishes nothing: the
// read carries no signature, and a PCR can be extended in the window between
// the quote and the read. bindQuotedPCRs closes the gap by requiring the
// values that were read to reproduce the digest inside the signed body, and
// by requiring the body's extraData to be the nonce this process just
// generated.
//
// Every TPM structure here is parsed and checked by go-xkms's evidence
// primitives (go-xkms/sdk/go/evidence) and every bank mapping comes from
// go-xkms (xkmssdk.ParsePCRBankAlgID). Nothing in this file hand-rolls a TPM
// structure or recomputes a digest.

// boundPCRs is a PCR read that has been proven to agree with a signed quote.
// Its values are the only ones Attest will compare against a golden set.
type boundPCRs struct {
	// bank is the PCR bank the signed selection named.
	bank string

	// values are the read PCR values, keyed by index, that reproduce the
	// signed pcrDigest.
	values map[uint32][]byte
}

// bindQuotedPCRs proves that the PCR values read back from the TPM are the
// values the TPM committed to when it signed quoted, and that the quote is
// fresh.
//
// What this establishes: the returned values are exactly the ones covered by
// the signed pcrDigest, and the signed body carries this attestation's nonce.
// A TOCTOU change between the quote and the read, or a tampered read path,
// makes the values fail to reproduce the signed digest and is rejected.
//
// What this does NOT establish: that the signature over quoted verifies under
// a trusted attestation key. That check needs the AK public key and its
// certificate chain, neither of which the narrow HostTPM seam exposes, and it
// belongs to the remote verifier that consumes ContainerAttestation.Quoted and
// .Signature. Locally, the quote body is trusted because it came from the
// host's own TPM handle; what is being defended against here is a divergence
// between that body and the separate PCR read.
//
// Every check is go-xkms's evidence primitive: ParseQuote (a TPM-generated
// TPM2_Quote over exactly one accepted bank), VerifyQualifyingData (the nonce,
// in constant time) and VerifyPCRValues (the reported set equals the
// selection and hashes to the signed digest). Nothing here re-derives the
// digest or decodes a selection bitmap.
func bindQuotedPCRs(image string, quoted, nonce []byte, banks []xkmssdk.PCRBank) (*boundPCRs, error) {
	quote, err := evidence.ParseQuote(quoted)
	if err != nil {
		return nil, &container.QuoteBindingError{
			Image:  image,
			Reason: "signed quote body is not a single-bank TPM2_Quote",
			Cause:  err,
		}
	}

	// Freshness: the nonce must be inside the signed body, not merely
	// alongside it.
	if err := quote.VerifyQualifyingData(nonce); err != nil {
		return nil, &container.QuoteBindingError{
			Image:  image,
			Reason: "signed quote does not carry the nonce this attestation generated",
			Cause:  err,
		}
	}

	bankName, err := container.PCRBankName(uint16(quote.Bank))
	if err != nil {
		return nil, err
	}
	read, err := flattenPCRBanks(banks, bankName)
	if err != nil {
		return nil, err
	}

	reported := make(map[int][]byte, len(quote.Selected))
	for _, index := range quote.Selected {
		value, ok := read[uint32(index)]
		if !ok {
			return nil, &container.QuoteBindingError{
				Image: image,
				Reason: "PCR " + strconv.Itoa(index) + " is in the signed selection but absent from the " +
					bankName + " read",
			}
		}
		reported[index] = value
	}

	if err := quote.VerifyPCRValues(reported); err != nil {
		return nil, &container.QuotedPCRDigestMismatchError{
			Image:  image,
			Bank:   bankName,
			Signed: bytes.Clone(quote.PCRDigest),
			Cause:  err,
		}
	}

	values := make(map[uint32][]byte, len(reported))
	for index, value := range reported {
		values[uint32(index)] = value
	}
	return &boundPCRs{bank: bankName, values: values}, nil
}

// quoteBank returns the hash of the PCR bank the host TPM quotes. A go-xkms
// quote covers the bank of its attestation key's hash algorithm, so the
// reference PCRs are chosen in that bank before quoting. A quote that covers
// another bank anyway is caught downstream: the Verifier compares the
// reference values in the bank the quote names. SHA-1 is refused, as
// everywhere else.
func (r *TPMAttestingRuntime) quoteBank(image string) (crypto.Hash, error) {
	hash, _, err := r.quoteBankNamed(image)
	return hash, err
}

// quoteBankNamed returns the attestation key's quote bank as quoteBank does,
// with the bank's name (PCRBankName) for comparing with a measurement bank.
func (r *TPMAttestingRuntime) quoteBankNamed(image string) (crypto.Hash, string, error) {
	attrs, err := r.tpm.IAKAttributes()
	if err != nil {
		return 0, "", &container.ContainerQuoteError{Image: image, Cause: err}
	}
	if attrs == nil || attrs.TPMAttributes == nil {
		return 0, "", &container.PCRBankUnavailableError{Requested: "the attestation key names no TPM hash algorithm"}
	}
	name, err := container.PCRBankName(uint16(attrs.TPMAttributes.HashAlg))
	if err != nil {
		return 0, "", err
	}
	hash, err := attrs.TPMAttributes.HashAlg.Hash()
	if err != nil {
		return 0, "", &container.PCRBankUnavailableError{Requested: name}
	}
	return hash, name, nil
}

// flattenPCRBanks reduces the multi-bank PCR read to a single index->digest
// map for the named bank.
//
// The match is case-insensitive: go-xkms ReadPCRs reports "SHA256" while every
// bank name in this package (and in a ContainerSpec) is lowercase, and an
// exact comparison silently missed on every multi-bank host. A bank that is
// genuinely absent is an error, never a fallback to whichever bank happened to
// be first — reading PCRs from an unintended bank produces measurements that
// look valid and mean nothing.
func flattenPCRBanks(banks []xkmssdk.PCRBank, name string) (map[uint32][]byte, error) {
	for _, bank := range banks {
		if !strings.EqualFold(bank.Algorithm, name) {
			continue
		}
		out := make(map[uint32][]byte, len(bank.PCRs))
		for _, pcr := range bank.PCRs {
			if pcr.ID < 0 {
				continue
			}
			value := make([]byte, len(pcr.Value))
			copy(value, pcr.Value)
			out[uint32(pcr.ID)] = value
		}
		return out, nil
	}

	available := make([]string, 0, len(banks))
	for _, bank := range banks {
		available = append(available, bank.Algorithm)
	}
	return nil, &container.PCRBankUnavailableError{Requested: name, Available: available}
}
