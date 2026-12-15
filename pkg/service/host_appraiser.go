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

package service

import (
	"bytes"
	"context"
	"crypto"
	"encoding/pem"
	stderrors "errors"
	"fmt"
	"slices"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

var (
	// ErrHostAppraiserNoStore is returned by NewHostAppraiser when no
	// attestation store is supplied: without one there are no reference
	// values to appraise against.
	ErrHostAppraiserNoStore = &errors.QBError{Code: errors.ErrInvalidInput, Op: "service.NewHostAppraiser", Err: errHostAppraiserNoStore}

	errHostAppraiserNoStore = stderrors.New("an attestation store is required")

	// ErrHostAppraiserExternalVerifier is returned by every HostAppraiser
	// verb (ReferencePCRs, ApproveLaunch, AppraiseHost) when the appraiser
	// was built with an injected AttestationVerifier
	// (WithAttestationVerifier). The host appraiser reads the in-tree
	// AttestationStore, while the public Verifier verbs then write to the
	// injected verifier: a revocation made through the verifier would not
	// reach the in-tree store, so admission fails closed instead of
	// trusting it.
	ErrHostAppraiserExternalVerifier = &errors.QBError{Code: errors.ErrPreconditionFailed, Op: "service.HostAppraiser", Err: errHostAppraiserExternalVerifier}

	errHostAppraiserExternalVerifier = stderrors.New("an injected attestation verifier owns the endorsements and reference values; the in-tree host appraisal would read a different store")
)

// hostAppraiser is the Verifier seen through orchestration's HostAppraiser
// seam: a TPMAttestingRuntime collects and binds the host evidence, and the
// Verifier appraises it against signed reference values.
type hostAppraiser struct {
	svc *attestationService
}

var _ orchestration.LaunchApprover = (*hostAppraiser)(nil)

// NewHostAppraiser returns the Verifier over store as an
// orchestration.HostAppraiser, for NewTPMAttestingRuntime. store must hold
// the tenant's ak-root and reference-signer endorsements and the reference
// values a ContainerSpec names; pass the same store the server's Verifier
// uses so the records an operator stores are the ones appraised against.
func NewHostAppraiser(store AttestationStore, opts ...AttestationOption) (orchestration.HostAppraiser, error) {
	if store == nil {
		return nil, ErrHostAppraiserNoStore
	}
	svc := &attestationService{now: time.Now}
	for _, opt := range opts {
		opt(svc)
	}
	svc.store = store
	return &hostAppraiser{svc: svc}, nil
}

// ReferencePCRs returns the PCR indices the named reference values cover in
// bank, ascending. The signed CoRIM is verified again, as appraisal does, so
// the registers to quote come from values a reference signer still endorses.
// Digests in other banks are not counted: the baseline compares in the
// quoted bank only.
func (a *hostAppraiser) ReferencePCRs(ctx context.Context, name string, bank crypto.Hash) ([]uint32, error) {
	const op = "HostAppraiser.ReferencePCRs"
	if a.svc.appraiser != nil {
		return nil, ErrHostAppraiserExternalVerifier
	}
	record, err := a.svc.GetReferenceValues(ctx, &GetReferenceValuesRequest{Name: name})
	if err != nil {
		return nil, err
	}
	store, err := a.svc.verifierStore(op)
	if err != nil {
		return nil, err
	}
	manifest, err := a.svc.verifyCoRIM(ctx, store, record.SignedCoRIM)
	if err != nil {
		return nil, verifierError(op, errors.ErrInvalidInput, err)
	}
	var digests map[int][][]byte
	if slices.Contains(referenceBanks, bank) {
		digests, err = manifest.PCRDigests(bank)
		if err != nil {
			return nil, verifierError(op, errors.ErrInvalidInput, &ReferenceValuesRejectedError{Reason: err.Error(), Cause: err})
		}
	}
	if len(digests) == 0 {
		return nil, verifierError(op, errors.ErrInvalidInput, &orchestration.ReferenceBankUncoveredError{ReferenceValues: name, Bank: bank})
	}
	pcrs := make([]uint32, 0, len(digests))
	for idx := range digests {
		pcrs = append(pcrs, uint32(idx)) // #nosec G115 -- PCRDigests bounds idx to 0..23
	}
	slices.Sort(pcrs)
	return pcrs, nil
}

// ApproveLaunch implements orchestration.LaunchApprover. It loads and
// re-verifies the named signed reference values as the baseline appraisal
// does, and approves the launch only when they list the from-reset value of
// measurement on pcr in bank. Reference values that do not name pcr, or
// cannot be read or are no longer endorsed, refuse the launch.
func (a *hostAppraiser) ApproveLaunch(ctx context.Context, name string, pcr int, bank crypto.Hash, measurement []byte) error {
	const op = "HostAppraiser.ApproveLaunch"
	if a.svc.appraiser != nil {
		return ErrHostAppraiserExternalVerifier
	}
	refused := &orchestration.LaunchNotApprovedError{ReferenceValues: name, PCR: pcr}
	if name == "" || validateAttestationName(name) != nil {
		return refused
	}
	store, err := a.svc.verifierStore(op)
	if err != nil {
		return err
	}
	record, err := a.svc.loadReferenceValues(ctx, store, name)
	if err != nil {
		var missing *AttestationRecordNotFoundError
		if stderrors.As(err, &missing) {
			return refused
		}
		return err
	}
	manifest, err := a.svc.verifyCoRIM(ctx, store, record.SignedCoRIM)
	if err != nil {
		var rejected *ReferenceValuesRejectedError
		if stderrors.As(err, &rejected) {
			return refused
		}
		return err
	}
	if !slices.Contains(referenceBanks, bank) {
		return refused
	}
	reference, err := manifest.PCRDigests(bank)
	if err != nil {
		return refused
	}
	listed, named := reference[pcr]
	if !named || !admits(listed, launchFromReset(bank, measurement)) {
		return refused
	}
	return nil
}

// AppraiseHost appraises the host evidence with AppraiseQuote and reports
// every check that did not pass, with the divergent PCRs on the baseline.
func (a *hostAppraiser) AppraiseHost(ctx context.Context, ev *orchestration.HostEvidence) (*orchestration.HostAppraisal, error) {
	if ev == nil {
		return nil, ErrAttestationNilRequest
	}
	if a.svc.appraiser != nil {
		return nil, ErrHostAppraiserExternalVerifier
	}
	req := &AppraiseQuoteRequest{
		Quote:           ev.Quoted,
		Signature:       ev.Signature,
		Nonce:           ev.Nonce,
		PCRs:            ev.PCRs,
		EventLog:        ev.EventLog,
		ReferenceValues: ev.ReferenceValues,
		PCRBank:         ev.PCRBank,
		LaunchLog:       ev.LaunchLog,
	}
	if ev.AKCertificate != nil {
		req.AKCertificatePEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ev.AKCertificate.Raw})
	}
	result, divergences, launchDivergences, err := a.svc.appraiseQuote(ctx, req, ev)
	if err != nil {
		return nil, err
	}

	appraisal := &orchestration.HostAppraisal{
		Verified:             result.Verified,
		CryptographicFailure: result.CryptographicFailure,
	}
	for _, check := range result.Checks {
		if check.Outcome != AppraisalForged && check.Outcome != AppraisalAbsent {
			continue
		}
		failure := orchestration.HostAppraisalFailure{
			Check:   check.Name,
			Outcome: string(check.Outcome),
			Reason:  check.Reason,
		}
		if check.Name == AppraisalCheckBaseline {
			for _, d := range divergences {
				failure.PCRs = append(failure.PCRs, orchestration.PCRDivergence{
					Index:    uint32(d.Index),
					Expected: d.Expected,
					Quoted:   d.Quoted,
				})
			}
		}
		if check.Name == AppraisalCheckLaunchLog {
			failure.PCRs = append(failure.PCRs, launchDivergences...)
		}
		appraisal.Failures = append(appraisal.Failures, failure)
	}
	return appraisal, nil
}

// appraiseLaunchLog replays a measured launch's node measurement log for
// each launch register and compares the result with the quoted value. The
// quote is signed and bound to the read PCRs, so a log that does not
// reproduce the quoted register is forged, truncated or padded. It returns
// nil when the evidence carries no log (below the measured tier) or every
// register replays.
func appraiseLaunchLog(ev *orchestration.HostEvidence) *orchestration.HostAppraisalFailure {
	if ev.LaunchLog == nil {
		return nil
	}
	failure := &orchestration.HostAppraisalFailure{
		Check:   AppraisalCheckLaunchLog,
		Outcome: string(AppraisalForged),
	}
	// The replay reads only the quoted bank, so a launch register extended in
	// another bank would pass unseen. Entries on other registers are other
	// containers' launches and are left alone.
	for _, entry := range ev.LaunchLog {
		if entry.Bank == ev.PCRBank || !slices.ContainsFunc(ev.LaunchPCRs, func(index uint32) bool { return int(index) == entry.PCR }) {
			continue
		}
		failure.Reason = fmt.Sprintf("launch PCR %d is logged in bank %s but quoted in bank %s", entry.PCR, entry.Bank, ev.PCRBank)
		return failure
	}
	for _, index := range ev.LaunchPCRs {
		quoted, ok := ev.PCRs[index]
		if !ok {
			failure.Reason = fmt.Sprintf("launch PCR %d is not quoted", index)
			return failure
		}
		replayed, err := orchestration.ReplayMeasurementLog(ev.LaunchLog, int(index), ev.PCRBank)
		if err != nil {
			failure.Reason = err.Error()
			return failure
		}
		if !bytes.Equal(replayed, quoted) {
			failure.Reason = fmt.Sprintf("measurement log does not reproduce quoted PCR %d", index)
			failure.PCRs = append(failure.PCRs, orchestration.PCRDivergence{
				Index:    index,
				Expected: [][]byte{replayed},
				Quoted:   quoted,
			})
		}
	}
	if len(failure.PCRs) > 0 {
		return failure
	}
	return nil
}
