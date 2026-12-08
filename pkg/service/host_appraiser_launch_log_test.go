package service

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/measurementlogtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
)

// launchLogEvidence builds evidence whose launch log holds one anchored
// launch on PCR 16 and whose quoted PCR 16 is quoted.
func launchLogEvidence(t *testing.T, quoted []byte) *orchestration.HostEvidence {
	t.Helper()
	log := []orchestration.MeasurementLogEntry{
		{Sequence: 0, Kind: orchestration.MeasurementLogAnchor, Base: make([]byte, sha256.Size), PCR: 16, Bank: "sha256"},
	}
	return &orchestration.HostEvidence{
		PCRs:       map[uint32][]byte{16: quoted},
		PCRBank:    "sha256",
		LaunchPCRs: []uint32{16},
		LaunchLog:  log,
	}
}

func TestAppraiseLaunchLog(t *testing.T) {
	zero := make([]byte, sha256.Size)

	t.Run("NoLogBelowMeasuredTier", func(t *testing.T) {
		ev := launchLogEvidence(t, bytes.Repeat([]byte{1}, sha256.Size))
		ev.LaunchLog = nil
		if failure := appraiseLaunchLog(ev); failure != nil {
			t.Fatalf("evidence without a log must not be replayed, got %+v", failure)
		}
	})

	t.Run("ReplayedRegisterPasses", func(t *testing.T) {
		// An anchor-only log replays to its base.
		ev := launchLogEvidence(t, zero)
		ev.LaunchLog = chainedLog(t, ev.LaunchLog)
		if failure := appraiseLaunchLog(ev); failure != nil {
			t.Fatalf("unexpected failure %+v", failure)
		}
	})

	t.Run("DivergentRegisterIsForged", func(t *testing.T) {
		quoted := bytes.Repeat([]byte{7}, sha256.Size)
		ev := launchLogEvidence(t, quoted)
		ev.LaunchLog = chainedLog(t, ev.LaunchLog)
		failure := appraiseLaunchLog(ev)
		if failure == nil || failure.Check != AppraisalCheckLaunchLog || failure.Outcome != string(AppraisalForged) {
			t.Fatalf("expected a forged launch-log failure, got %+v", failure)
		}
		if len(failure.PCRs) != 1 || failure.PCRs[0].Index != 16 || !bytes.Equal(failure.PCRs[0].Quoted, quoted) {
			t.Fatalf("failure must name PCR 16, got %+v", failure.PCRs)
		}
	})

	t.Run("UnquotedLaunchRegisterIsForged", func(t *testing.T) {
		ev := launchLogEvidence(t, zero)
		ev.LaunchLog = chainedLog(t, ev.LaunchLog)
		delete(ev.PCRs, 16)
		if failure := appraiseLaunchLog(ev); failure == nil {
			t.Fatal("a launch register missing from the quote must fail")
		}
	})

	t.Run("BrokenChainIsForged", func(t *testing.T) {
		ev := launchLogEvidence(t, zero)
		if failure := appraiseLaunchLog(ev); failure == nil {
			t.Fatal("a log whose chain does not verify must fail")
		}
	})

	t.Run("LaunchRegisterInAnotherBankIsForged", func(t *testing.T) {
		// A launch logged in a bank the AK did not quote replays nothing in
		// the quoted bank, so it would pass unseen.
		ev := launchLogEvidence(t, zero)
		ev.LaunchLog = append(ev.LaunchLog, orchestration.MeasurementLogEntry{
			Sequence: 1, Kind: orchestration.MeasurementLogAnchor, Base: make([]byte, sha512.Size384), PCR: 16, Bank: "sha384",
		})
		ev.LaunchLog = chainedLog(t, ev.LaunchLog)
		failure := appraiseLaunchLog(ev)
		if failure == nil || failure.Check != AppraisalCheckLaunchLog || failure.Outcome != string(AppraisalForged) {
			t.Fatalf("expected a forged launch-log failure, got %+v", failure)
		}
		if !strings.Contains(failure.Reason, "sha384") {
			t.Fatalf("reason %q must name the logged bank", failure.Reason)
		}
	})
}

// chainedLog numbers and chains entries the way the node's log does.
func chainedLog(t *testing.T, entries []orchestration.MeasurementLogEntry) []orchestration.MeasurementLogEntry {
	t.Helper()
	out := measurementlogtest.ChainMeasurementLog(entries)
	if err := orchestration.VerifyMeasurementLog(out); err != nil {
		t.Fatalf("VerifyMeasurementLog: %v", err)
	}
	return out
}

// realLaunchLog is a log of one measured launch on PCR 16, with the
// register value the launch leaves behind.
func realLaunchLog(t *testing.T) ([]orchestration.MeasurementLogEntry, []byte) {
	t.Helper()
	spec := &orchestration.ContainerSpec{
		Image:      "alpine@sha256:" + strings.Repeat("01", sha256.Size),
		TrustLevel: orchestration.TrustLevelMeasured,
		TrustLabel: "launch-log",
	}
	policy := orchestration.LaunchPolicy{
		TrustLevel:      orchestration.TrustLevelMeasured,
		MeasurementPCR:  16,
		MeasurementBank: "sha256",
	}
	measurement, err := orchestration.LaunchMeasurementUnder(spec, policy)
	if err != nil {
		t.Fatalf("LaunchMeasurementUnder: %v", err)
	}
	configDigest, err := orchestration.ContainerConfigDigest(spec)
	if err != nil {
		t.Fatalf("ContainerConfigDigest: %v", err)
	}
	log := chainedLog(t, []orchestration.MeasurementLogEntry{
		{Kind: orchestration.MeasurementLogAnchor, Base: make([]byte, sha256.Size), PCR: 16, Bank: "sha256"},
		{
			Kind: orchestration.MeasurementLogLaunch, Image: spec.Image, ImageDigest: spec.ResolvedImageDigest(),
			ConfigDigest: configDigest, PolicyDigest: policy.Digest(), TrustLabel: spec.TrustLabel,
			PCR: 16, Bank: "sha256", Measurement: measurement,
		},
	})
	h := sha256.Sum256(measurement)
	return log, attestationtest.ExtendSHA256(make([]byte, sha256.Size), h[:])
}

func TestAppraiseHost_ForgedLaunchLogIsRecordedAsFailed(t *testing.T) {
	w, appraiser := newHostAppraiserWorld(t)
	log, launched := realLaunchLog(t)
	pcrs := map[uint32][]byte{16: launched}
	w.putReferenceValues(t, "launched", pcrs)
	results, err := NewAttestationResults(w.store)
	if err != nil {
		t.Fatalf("NewAttestationResults: %v", err)
	}
	appraise := func(t *testing.T, launchLog []orchestration.MeasurementLogEntry) (*orchestration.HostAppraisal, *AttestationResult) {
		t.Helper()
		ev := w.hostEvidence(t, pcrs, "launched")
		ev.PCRBank = "sha256"
		ev.LaunchPCRs = []uint32{16}
		ev.LaunchLog = launchLog
		appraisal, err := appraiser.AppraiseHost(w.ctx, ev)
		if err != nil {
			t.Fatalf("AppraiseHost: %v", err)
		}
		rec, found, err := results.Latest(w.ctx, w.ak.CertificatePEM())
		if err != nil || !found {
			t.Fatalf("Latest: found %v, err %v", found, err)
		}
		return appraisal, &rec.Result
	}
	launchCheck := func(result *AttestationResult) *AppraisalCheck {
		for i := range result.Checks {
			if result.Checks[i].Name == AppraisalCheckLaunchLog {
				return &result.Checks[i]
			}
		}
		return nil
	}

	t.Run("MatchingLogIsRecordedVerified", func(t *testing.T) {
		appraisal, stored := appraise(t, log)
		if !appraisal.Verified || !stored.Verified {
			t.Fatalf("appraisal %+v, stored %+v: want both verified", appraisal, stored)
		}
		if check := launchCheck(stored); check == nil || check.Outcome != AppraisalPass {
			t.Fatalf("stored checks %+v, want a passing launch-log check", stored.Checks)
		}
	})

	t.Run("ForgedLogIsRecordedFailed", func(t *testing.T) {
		// The producer clears a field and re-chains: the chain verifies, the
		// entry no longer matches its measurement.
		forged := append([]orchestration.MeasurementLogEntry(nil), log...)
		forged[1].TrustLabel = "someone-else"
		forged = chainedLog(t, forged)
		appraisal, stored := appraise(t, forged)
		if appraisal.Verified || !appraisal.CryptographicFailure {
			t.Fatalf("appraisal = %+v, want a cryptographic failure", appraisal)
		}
		if stored.Verified || !stored.CryptographicFailure {
			t.Fatalf("stored result = %+v, want it not verified", stored)
		}
		if check := launchCheck(stored); check == nil || check.Outcome != AppraisalForged {
			t.Fatalf("stored checks %+v, want a forged launch-log check", stored.Checks)
		}
		if failure := failureOf(appraisal, AppraisalCheckLaunchLog); failure == nil || failure.Outcome != string(AppraisalForged) {
			t.Fatalf("failures = %+v, want a forged launch log", appraisal.Failures)
		}
	})
}

// TestAppraiseHost_BootBaselineRefusesAnUnapprovedLaunch checks that a
// baseline of boot registers only does not admit a measured launch, however
// consistently the launch log replays it from the reset value: log
// consistency alone does not authorize a launch, so the signed reference
// values must list it. The boot registers are still judged by the baseline.
func TestAppraiseHost_BootBaselineRefusesAnUnapprovedLaunch(t *testing.T) {
	w, appraiser := newHostAppraiserWorld(t)
	log, launched := realLaunchLog(t)
	zero := make([]byte, sha256.Size)
	w.putReferenceValues(t, "boot", map[uint32][]byte{7: zero})
	appraise := func(t *testing.T, pcrs map[uint32][]byte, launchLog []orchestration.MeasurementLogEntry) *orchestration.HostAppraisal {
		t.Helper()
		ev := w.hostEvidence(t, pcrs, "boot")
		ev.PCRBank = "sha256"
		ev.LaunchPCRs = []uint32{16}
		ev.LaunchLog = launchLog
		appraisal, err := appraiser.AppraiseHost(w.ctx, ev)
		if err != nil {
			t.Fatalf("AppraiseHost: %v", err)
		}
		return appraisal
	}

	appraisal := appraise(t, map[uint32][]byte{7: zero, 16: launched}, log)
	if appraisal.Verified {
		t.Fatalf("appraisal = %+v: a boot baseline must not admit a launch the reference values do not approve", appraisal)
	}
	failure := failureOf(appraisal, AppraisalCheckBaseline)
	if failure == nil || !strings.Contains(failure.Reason, "PCR 16") {
		t.Fatalf("failures %+v: want a baseline failure naming PCR 16", appraisal.Failures)
	}

	t.Run("NonZeroAnchorIsRefused", func(t *testing.T) {
		reanchored := append([]orchestration.MeasurementLogEntry(nil), log...)
		reanchored[0].Base = bytes.Repeat([]byte{0x11}, sha256.Size)
		reanchored = chainedLog(t, reanchored)
		if _, err := orchestration.ReplayMeasurementLog(reanchored, 16, "sha256"); err == nil {
			t.Fatal("ReplayMeasurementLog accepted a non-zero anchor")
		}
		if appraisal := appraise(t, map[uint32][]byte{7: zero, 16: launched}, reanchored); appraisal.Verified {
			t.Fatalf("appraisal = %+v: a launch log with a non-zero anchor must not verify", appraisal)
		}
	})

	t.Run("BootPCRStillJudged", func(t *testing.T) {
		if appraisal := appraise(t, map[uint32][]byte{7: bytes.Repeat([]byte{0x22}, sha256.Size), 16: launched}, log); appraisal.Verified {
			t.Fatalf("appraisal = %+v: a boot register off the baseline must not verify", appraisal)
		}
	})

	appraiseUnder := func(t *testing.T, referenceValues string) *orchestration.HostAppraisal {
		t.Helper()
		ev := w.hostEvidence(t, map[uint32][]byte{7: zero, 16: launched}, referenceValues)
		ev.PCRBank = "sha256"
		ev.LaunchPCRs = []uint32{16}
		ev.LaunchLog = log
		appraisal, err := appraiser.AppraiseHost(w.ctx, ev)
		if err != nil {
			t.Fatalf("AppraiseHost: %v", err)
		}
		return appraisal
	}

	t.Run("UnlistedLaunchIsRefused", func(t *testing.T) {
		// Reference values that name the launch register list the launches
		// they approve; a launch they do not list is refused, however
		// consistent its log.
		w.putReferenceValues(t, "boot-launch", map[uint32][]byte{7: zero, 16: bytes.Repeat([]byte{0x33}, sha256.Size)})
		appraisal := appraiseUnder(t, "boot-launch")
		if appraisal.Verified {
			t.Fatalf("appraisal = %+v: a launch the reference values do not list must not verify", appraisal)
		}
		if failureOf(appraisal, AppraisalCheckBaseline) == nil {
			t.Fatalf("failures %+v do not name the baseline check", appraisal.Failures)
		}
	})

	t.Run("ListedLaunchIsAdmitted", func(t *testing.T) {
		w.putReferenceValues(t, "boot-listed-launch", map[uint32][]byte{7: zero, 16: launched})
		if appraisal := appraiseUnder(t, "boot-listed-launch"); !appraisal.Verified {
			t.Fatalf("appraisal = %+v: a launch the reference values list must verify", appraisal)
		}
	})
}

// TestAppraiseHost_BootBaselineWithLaunchApprovalAdmits pins the positive
// twin: boot reference values that also list the launch's from-reset value
// admit a launch the log replays from reset.
func TestAppraiseHost_BootBaselineWithLaunchApprovalAdmits(t *testing.T) {
	w, appraiser := newHostAppraiserWorld(t)
	log, launched := realLaunchLog(t)
	zero := make([]byte, sha256.Size)
	w.putReferenceValues(t, "boot-approved-launch", map[uint32][]byte{7: zero, 16: launched})
	ev := w.hostEvidence(t, map[uint32][]byte{7: zero, 16: launched}, "boot-approved-launch")
	ev.PCRBank = "sha256"
	ev.LaunchPCRs = []uint32{16}
	ev.LaunchLog = log
	appraisal, err := appraiser.AppraiseHost(w.ctx, ev)
	if err != nil {
		t.Fatalf("AppraiseHost: %v", err)
	}
	if !appraisal.Verified {
		t.Fatalf("appraisal = %+v: reference values approving the launch must admit it", appraisal)
	}
}

// appraiseAtReset appraises a quote whose launch register PCR 16 is still at
// reset under reference values that require the launched value on it.
func appraiseAtReset(t *testing.T, name string, launchLog []orchestration.MeasurementLogEntry) *orchestration.HostAppraisal {
	t.Helper()
	w, appraiser := newHostAppraiserWorld(t)
	_, launched := realLaunchLog(t)
	zero := make([]byte, sha256.Size)
	w.putReferenceValues(t, name, map[uint32][]byte{7: zero, 16: launched})
	ev := w.hostEvidence(t, map[uint32][]byte{7: zero, 16: zero}, name)
	ev.PCRBank = "sha256"
	ev.LaunchPCRs = []uint32{16}
	ev.LaunchLog = launchLog
	appraisal, err := appraiser.AppraiseHost(w.ctx, ev)
	if err != nil {
		t.Fatalf("AppraiseHost: %v", err)
	}
	return appraisal
}

func assertBaselineDivergesOnPCR16(t *testing.T, appraisal *orchestration.HostAppraisal) {
	t.Helper()
	if appraisal.Verified {
		t.Fatalf("appraisal = %+v: a launch register at reset must not pass a reference that requires a launch", appraisal)
	}
	failure := failureOf(appraisal, AppraisalCheckBaseline)
	if failure == nil || !strings.Contains(failure.Reason, "PCR [16] diverges") {
		t.Fatalf("failures %+v: want a baseline divergence naming PCR 16", appraisal.Failures)
	}
}

func TestAppraiseHost_EmptyLaunchLogKeepsSignedComparison(t *testing.T) {
	assertBaselineDivergesOnPCR16(t, appraiseAtReset(t, "empty-launch-log", []orchestration.MeasurementLogEntry{}))
}

func TestAppraiseHost_AnchorOnlyLogKeepsSignedComparison(t *testing.T) {
	log := chainedLog(t, []orchestration.MeasurementLogEntry{
		{Kind: orchestration.MeasurementLogAnchor, Base: make([]byte, sha256.Size), PCR: 16, Bank: "sha256"},
	})
	assertBaselineDivergesOnPCR16(t, appraiseAtReset(t, "anchor-only-log", log))
}

// twoIdenticalLaunches returns a log of two identical approved launches on
// PCR 16, the from-reset value of one launch and the register after both.
func twoIdenticalLaunches(t *testing.T) ([]orchestration.MeasurementLogEntry, []byte, []byte) {
	t.Helper()
	log, launched := realLaunchLog(t)
	log = chainedLog(t, append(append([]orchestration.MeasurementLogEntry(nil), log...), log[1]))
	h := sha256.Sum256(log[1].Measurement)
	return log, launched, attestationtest.ExtendSHA256(launched, h[:])
}

func TestAppraiseHost_LaunchOnlyReferenceAdmitsSecondIdenticalLaunch(t *testing.T) {
	w, appraiser := newHostAppraiserWorld(t)
	log, launched, cumulative := twoIdenticalLaunches(t)
	w.putReferenceValues(t, "launch-only", map[uint32][]byte{16: launched})
	ev := w.hostEvidence(t, map[uint32][]byte{16: cumulative}, "launch-only")
	ev.PCRBank = "sha256"
	ev.LaunchPCRs = []uint32{16}
	ev.LaunchLog = log
	appraisal, err := appraiser.AppraiseHost(w.ctx, ev)
	if err != nil {
		t.Fatalf("AppraiseHost: %v", err)
	}
	if !appraisal.Verified {
		t.Fatalf("appraisal = %+v: a second identical approved launch must verify", appraisal)
	}
}

// workloadLaunch is a measured launch entry of one workload on PCR 16.
func workloadLaunch(t *testing.T, digestByte, label string) orchestration.MeasurementLogEntry {
	t.Helper()
	spec := &orchestration.ContainerSpec{
		Image:      "alpine@sha256:" + strings.Repeat(digestByte, sha256.Size),
		TrustLevel: orchestration.TrustLevelMeasured,
		TrustLabel: label,
	}
	policy := orchestration.LaunchPolicy{
		TrustLevel:      orchestration.TrustLevelMeasured,
		MeasurementPCR:  16,
		MeasurementBank: "sha256",
	}
	measurement, err := orchestration.LaunchMeasurementUnder(spec, policy)
	if err != nil {
		t.Fatalf("LaunchMeasurementUnder: %v", err)
	}
	configDigest, err := orchestration.ContainerConfigDigest(spec)
	if err != nil {
		t.Fatalf("ContainerConfigDigest: %v", err)
	}
	return orchestration.MeasurementLogEntry{
		Kind: orchestration.MeasurementLogLaunch, Image: spec.Image, ImageDigest: spec.ResolvedImageDigest(),
		ConfigDigest: configDigest, PolicyDigest: policy.Digest(), TrustLabel: spec.TrustLabel,
		PCR: 16, Bank: "sha256", Measurement: measurement,
	}
}

func TestAppraiseHost_LaunchLogJudgesEachWorkloadByItsOwnReference(t *testing.T) {
	w, appraiser := newHostAppraiserWorld(t)
	a := workloadLaunch(t, "0a", "tenant-a")
	b := workloadLaunch(t, "0b", "tenant-b")
	fromReset := func(e orchestration.MeasurementLogEntry) []byte {
		h := sha256.Sum256(e.Measurement)
		return attestationtest.ExtendSHA256(make([]byte, sha256.Size), h[:])
	}
	// Disjoint signed baselines: each lists only its own launch.
	w.putReferenceValues(t, "workload-a", map[uint32][]byte{16: fromReset(a)})
	w.putReferenceValues(t, "workload-b", map[uint32][]byte{16: fromReset(b)})
	w.putReferenceValues(t, "workload-c", map[uint32][]byte{16: bytes.Repeat([]byte{0x44}, sha256.Size)})

	log := chainedLog(t, []orchestration.MeasurementLogEntry{
		{Kind: orchestration.MeasurementLogAnchor, Base: make([]byte, sha256.Size), PCR: 16, Bank: "sha256"},
		a, b, a,
	})
	register := make([]byte, sha256.Size)
	for _, e := range []orchestration.MeasurementLogEntry{a, b, a} {
		h := sha256.Sum256(e.Measurement)
		register = attestationtest.ExtendSHA256(register, h[:])
	}
	appraise := func(t *testing.T, name string, quoted []byte) *orchestration.HostAppraisal {
		t.Helper()
		ev := w.hostEvidence(t, map[uint32][]byte{16: quoted}, name)
		ev.PCRBank = "sha256"
		ev.LaunchPCRs = []uint32{16}
		ev.LaunchLog = log
		appraisal, err := appraiser.AppraiseHost(w.ctx, ev)
		if err != nil {
			t.Fatalf("AppraiseHost: %v", err)
		}
		return appraisal
	}

	for _, name := range []string{"workload-a", "workload-b"} {
		if appraisal := appraise(t, name, register); !appraisal.Verified {
			t.Fatalf("%s: appraisal = %+v: another workload's approved launch must not refuse this one", name, appraisal)
		}
	}

	t.Run("WorkloadWithNoLaunchIsRefused", func(t *testing.T) {
		appraisal := appraise(t, "workload-c", register)
		if appraisal.Verified || failureOf(appraisal, AppraisalCheckBaseline) == nil {
			t.Fatalf("appraisal = %+v: a register holding none of the workload's launches must fail the baseline", appraisal)
		}
	})

	t.Run("ForgedExtraExtendIsRefused", func(t *testing.T) {
		forged := attestationtest.ExtendSHA256(register, bytes.Repeat([]byte{0x55}, sha256.Size))
		for _, name := range []string{"workload-a", "workload-b"} {
			appraisal := appraise(t, name, forged)
			if appraisal.Verified || failureOf(appraisal, AppraisalCheckLaunchLog) == nil {
				t.Fatalf("%s: appraisal = %+v: an extend the log does not record must fail the launch-log check", name, appraisal)
			}
		}
	})
}

func TestAppraiseQuote_LaunchLogMatchesAppraiseHost(t *testing.T) {
	w, appraiser := newHostAppraiserWorld(t)
	log, launched, cumulative := twoIdenticalLaunches(t)
	w.putReferenceValues(t, "launch-pair", map[uint32][]byte{16: launched})
	forged := attestationtest.ExtendSHA256(cumulative, bytes.Repeat([]byte{0x66}, sha256.Size))

	for _, tc := range []struct {
		name     string
		quoted   []byte
		verified bool
	}{
		{name: "TwoApprovedLaunches", quoted: cumulative, verified: true},
		{name: "ExtendTheLogDoesNotRecord", quoted: forged, verified: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev := w.hostEvidence(t, map[uint32][]byte{16: tc.quoted}, "launch-pair")
			ev.PCRBank = "sha256"
			ev.LaunchPCRs = []uint32{16}
			ev.LaunchLog = log
			host, err := appraiser.AppraiseHost(w.ctx, ev)
			if err != nil {
				t.Fatalf("AppraiseHost: %v", err)
			}
			req := &AppraiseQuoteRequest{
				AKCertificatePEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ev.AKCertificate.Raw}),
				Quote:            ev.Quoted,
				Signature:        ev.Signature,
				Nonce:            ev.Nonce,
				PCRs:             ev.PCRs,
				ReferenceValues:  ev.ReferenceValues,
				PCRBank:          ev.PCRBank,
				LaunchLog:        ev.LaunchLog,
			}
			public, err := w.svc.AppraiseQuote(w.ctx, req)
			if err != nil {
				t.Fatalf("AppraiseQuote: %v", err)
			}
			if host.Verified != tc.verified || public.Verified != tc.verified {
				t.Fatalf("AppraiseHost verified=%v (%+v), AppraiseQuote verified=%v (%+v): want both %v",
					host.Verified, host.Failures, public.Verified, public.Checks, tc.verified)
			}
			if host.CryptographicFailure != public.CryptographicFailure {
				t.Fatalf("cryptographic failure: AppraiseHost %v, AppraiseQuote %v", host.CryptographicFailure, public.CryptographicFailure)
			}

			// Without the log the public appraisal cannot exclude the
			// launch register and judges its cumulative value.
			req.LaunchLog, req.PCRBank = nil, ""
			bare, err := w.svc.AppraiseQuote(w.ctx, req)
			if err != nil {
				t.Fatalf("AppraiseQuote without the log: %v", err)
			}
			if bare.Verified {
				t.Fatalf("AppraiseQuote without the log verified %+v", bare.Checks)
			}
		})
	}
}

func TestAppraiseHost_LaunchOnlyReferenceRefusesUnquotedLaunchPCR(t *testing.T) {
	w, appraiser := newHostAppraiserWorld(t)
	log, launched, _ := twoIdenticalLaunches(t)
	zero := make([]byte, sha256.Size)
	w.putReferenceValues(t, "launch-only-unquoted", map[uint32][]byte{16: launched})
	ev := w.hostEvidence(t, map[uint32][]byte{7: zero}, "launch-only-unquoted")
	ev.PCRBank = "sha256"
	ev.LaunchPCRs = []uint32{16}
	ev.LaunchLog = log
	appraisal, err := appraiser.AppraiseHost(w.ctx, ev)
	if err != nil {
		t.Fatalf("AppraiseHost: %v", err)
	}
	if appraisal.Verified {
		t.Fatalf("appraisal = %+v: a launch register the quote does not prove must not verify", appraisal)
	}
	if failureOf(appraisal, AppraisalCheckBaseline) == nil {
		t.Fatalf("failures %+v do not name the baseline check", appraisal.Failures)
	}
}
