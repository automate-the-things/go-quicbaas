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
	"crypto"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
)

func measuredTestSpec(label string) *container.ContainerSpec {
	return &container.ContainerSpec{
		Image:           "alpine@" + testDigest,
		TrustLevel:      container.TrustLevelMeasured,
		ImageSignature:  testImageSignature(),
		TrustLabel:      label,
		ReferenceValues: "golden",
	}
}

func TestTPMAttestingRuntime_MeasurementLog(t *testing.T) {
	reference := map[uint32][]byte{7: make([]byte, sha256.Size)}

	t.Run("EachMeasuredLaunchIsLoggedAndReplays", func(t *testing.T) {
		specs := []*container.ContainerSpec{measuredTestSpec("a"), measuredTestSpec("b"), measuredTestSpec("c")}
		// Each launch is appraised on the launch register it just extended,
		// so the reference values admit the register after every launch.
		digests := []attestationtest.PCRDigest{{Index: 7, Hash: crypto.SHA256, Value: make([]byte, sha256.Size)}}
		register := make([]byte, sha256.Size)
		for _, spec := range specs {
			measurement, err := container.LaunchMeasurement(spec)
			if err != nil {
				t.Fatalf("LaunchMeasurement: %v", err)
			}
			register = expectedExtend(register, measurement)
			digests = append(digests, attestationtest.PCRDigest{Index: uint32(container.MeasurementPCRDefault), Hash: crypto.SHA256, Value: register})
			// The Verifier approves each launch before its extend by the
			// launch's from-reset value.
			digests = append(digests, attestationtest.PCRDigest{Index: uint32(container.MeasurementPCRDefault), Hash: crypto.SHA256,
				Value: expectedExtend(make([]byte, sha256.Size), measurement)})
		}
		tpm := newFakeHostTPM()
		rt, _ := newAttestingTestRuntimeDigests(t, tpm, digests)
		for _, spec := range specs {
			if _, err := rt.Run(t.Context(), spec); err != nil {
				t.Fatalf("Run: %v", err)
			}
		}

		entries := rt.MeasurementLog().Entries()
		if len(entries) != len(specs)+1 {
			t.Fatalf("log has %d entries, want an anchor and %d launches", len(entries), len(specs))
		}
		if anchor := entries[0]; anchor.Kind != container.MeasurementLogAnchor || anchor.PCR != container.MeasurementPCRDefault ||
			!bytes.Equal(anchor.Base, make([]byte, sha256.Size)) {
			t.Fatalf("entry 0 = %+v, want the zero anchor of the application PCR", anchor)
		}
		for i, spec := range specs {
			e := entries[i+1]
			i := i + 1
			configDigest, _ := container.ContainerConfigDigest(spec)
			policyDigest, _ := container.LaunchPolicyDigest(spec)
			measurement, _ := container.LaunchMeasurement(spec)
			if e.Sequence != uint64(i) || e.ImageDigest != testDigest ||
				e.ConfigDigest != configDigest || e.PolicyDigest != policyDigest ||
				e.TrustLabel != spec.TrustLabel || e.PCR != container.MeasurementPCRDefault ||
				e.Bank != container.DefaultMeasurementBank || !bytes.Equal(e.Measurement, measurement) {
				t.Fatalf("entry %d = %+v does not record the launch", i, e)
			}
		}

		got, err := container.ReplayMeasurementLog(entries, container.MeasurementPCRDefault, container.DefaultMeasurementBank)
		if err != nil {
			t.Fatalf("ReplayMeasurementLog: %v", err)
		}
		if want := tpm.pcr(uint32(container.MeasurementPCRDefault)); !bytes.Equal(got, want) {
			t.Fatalf("replay = %x, PCR holds %x", got, want)
		}
	})

	t.Run("FailedExtendLeavesNoEntry", func(t *testing.T) {
		tpm := newFakeHostTPM()
		tpm.extendErr = errors.New("pcr locked")
		rt, base := newAttestingTestRuntime(t, tpm, reference)

		if _, err := rt.Run(t.Context(), measuredTestSpec("a")); !errors.Is(err, container.ErrMeasurementFailed) {
			t.Fatalf("error %v does not wrap ErrMeasurementFailed", err)
		}
		if n := len(rt.MeasurementLog().Entries()); n != 0 {
			t.Fatalf("log has %d entries after a failed extend, want 0", n)
		}
		if base.launchCount() != 0 {
			t.Fatal("the container must not be launched when the measurement fails")
		}
	})

	t.Run("LowerTiersAreNotLogged", func(t *testing.T) {
		rt, _ := newAttestingTestRuntime(t, newFakeHostTPM(), reference)
		spec := measuredTestSpec("a")
		spec.TrustLevel = container.TrustLevelAttested
		if _, err := rt.Run(t.Context(), spec); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if n := len(rt.MeasurementLog().Entries()); n != 0 {
			t.Fatalf("log has %d entries below the measured tier, want 0", n)
		}
	})
}

func TestVerifyMeasurementLog(t *testing.T) {
	log := NewMeasurementLog()
	for _, label := range []string{"a", "b", "c"} {
		measurement, err := container.LaunchMeasurement(measuredTestSpec(label))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := log.record(container.MeasurementLogEntry{
			ImageDigest: testDigest, TrustLabel: label, PCR: container.MeasurementPCRDefault,
			Bank: container.DefaultMeasurementBank, Measurement: measurement,
		}, func() ([]byte, error) { return make([]byte, sha256.Size), nil }, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	entries := log.Entries()
	if err := container.VerifyMeasurementLog(entries); err != nil {
		t.Fatalf("VerifyMeasurementLog: %v", err)
	}

	tamper := map[string]func([]container.MeasurementLogEntry) []container.MeasurementLogEntry{
		"AlteredMeasurement": func(e []container.MeasurementLogEntry) []container.MeasurementLogEntry {
			e[1].Measurement[0] ^= 0xFF
			return e
		},
		"AlteredPolicy": func(e []container.MeasurementLogEntry) []container.MeasurementLogEntry {
			e[0].PolicyDigest = "sha256:00"
			return e
		},
		"DroppedEntry": func(e []container.MeasurementLogEntry) []container.MeasurementLogEntry {
			return append(e[:1], e[2:]...)
		},
		"Reordered": func(e []container.MeasurementLogEntry) []container.MeasurementLogEntry {
			e[0], e[1] = e[1], e[0]
			return e
		},
	}
	for name, mutate := range tamper {
		t.Run(name, func(t *testing.T) {
			forged := mutate(log.Entries())
			var logErr *container.MeasurementLogError
			if err := container.VerifyMeasurementLog(forged); !errors.As(err, &logErr) {
				t.Fatalf("expected *MeasurementLogError, got %v", err)
			}
			if _, err := container.ReplayMeasurementLog(forged, container.MeasurementPCRDefault, container.DefaultMeasurementBank); err == nil {
				t.Fatal("replay must refuse a forged log")
			}
		})
	}

	t.Run("EntriesAreCopies", func(t *testing.T) {
		copied := log.Entries()
		copied[1].Measurement[0] ^= 0xFF
		if err := container.VerifyMeasurementLog(log.Entries()); err != nil {
			t.Fatalf("mutating a returned entry changed the log: %v", err)
		}
	})

	t.Run("ReplaySkipsOtherRegistersAndRejectsUnknownBank", func(t *testing.T) {
		got, err := container.ReplayMeasurementLog(entries, 12, container.DefaultMeasurementBank)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, make([]byte, sha256.Size)) {
			t.Fatal("a register no entry names replays to zero")
		}
		if _, err := container.ReplayMeasurementLog(entries, container.MeasurementPCRDefault, "sha1"); err == nil {
			t.Fatal("expected sha1 to be refused")
		}
	})

	t.Run("AnchorAfterFirstUseIsRefused", func(t *testing.T) {
		// A second anchor would reset the replay and hide every launch
		// before it, so it is refused even when correctly chained.
		late := NewMeasurementLog()
		late.mu.Lock()
		for _, e := range entries {
			e.Sequence, e.Chain = 0, ""
			late.appendLocked(e)
		}
		late.appendLocked(container.MeasurementLogEntry{
			Kind: container.MeasurementLogAnchor, Base: make([]byte, sha256.Size),
			PCR: container.MeasurementPCRDefault, Bank: container.DefaultMeasurementBank,
		})
		late.mu.Unlock()
		var logErr *container.MeasurementLogError
		if _, err := container.ReplayMeasurementLog(late.Entries(), container.MeasurementPCRDefault, container.DefaultMeasurementBank); !errors.As(err, &logErr) {
			t.Fatalf("expected *MeasurementLogError, got %v", err)
		}
	})
}

// TestTPMAttestingRuntime_AttestReplaysMeasurementLog proves the Verifier
// replays the node measurement log against the quoted launch register: the
// reference values admit the quoted value in both cases, so only the log
// replay can tell an explained register from an unexplained one.
func TestTPMAttestingRuntime_AttestReplaysMeasurementLog(t *testing.T) {
	spec := measuredTestSpec("prod-agent")
	measurement, err := container.LaunchMeasurement(spec)
	if err != nil {
		t.Fatalf("LaunchMeasurement: %v", err)
	}
	zero := make([]byte, sha256.Size)
	launched := expectedExtend(zero, measurement)

	t.Run("LoggedLaunchReplays", func(t *testing.T) {
		tpm := newFakeHostTPM()
		rt, _ := newAttestingTestRuntime(t, tpm, map[uint32][]byte{
			7:                                       zero,
			uint32(container.MeasurementPCRDefault): launched,
		})
		if _, err := rt.Run(t.Context(), spec); err != nil {
			t.Fatalf("Run: %v", err)
		}
		evidence, err := rt.Attest(t.Context(), spec, "container-1")
		if err != nil {
			t.Fatalf("Attest: %v", err)
		}
		if len(evidence.MeasurementLog) != 2 {
			t.Fatalf("evidence carries %d log entries, want an anchor and a launch", len(evidence.MeasurementLog))
		}
		replayed, err := container.ReplayMeasurementLog(evidence.MeasurementLog, container.MeasurementPCRDefault, evidence.PCRBank)
		if err != nil {
			t.Fatalf("ReplayMeasurementLog: %v", err)
		}
		if !bytes.Equal(replayed, evidence.PCRs[uint32(container.MeasurementPCRDefault)]) {
			t.Fatal("the evidence's log must replay to its quoted launch PCR")
		}
	})

	t.Run("RegisterNotAtResetIsRefused", func(t *testing.T) {
		// A node agent that finds the application PCR already extended, with
		// no stored log that replays to it, refuses the launch before any
		// extend: the log only anchors at the reset value.
		tpm := newFakeHostTPM()
		before := bytes.Repeat([]byte{0x5A}, sha256.Size)
		tpm.setPCR(uint32(container.MeasurementPCRDefault), before)
		// The reference approves the launch's from-reset value too, so the
		// launch passes the Verifier's pre-extend approval and reaches the
		// register check.
		rt, base := newAttestingTestRuntimeDigests(t, tpm, []attestationtest.PCRDigest{
			{Index: 7, Hash: crypto.SHA256, Value: zero},
			{Index: uint32(container.MeasurementPCRDefault), Hash: crypto.SHA256, Value: expectedExtend(before, measurement)},
			{Index: uint32(container.MeasurementPCRDefault), Hash: crypto.SHA256, Value: expectedExtend(zero, measurement)},
		})
		_, err := rt.Run(t.Context(), spec)
		if !errors.Is(err, container.ErrMeasurementFailed) || !errors.Is(err, container.ErrMeasurementRegisterNotReset) {
			t.Fatalf("Run = %v, want ErrMeasurementFailed and ErrMeasurementRegisterNotReset", err)
		}
		if got := tpm.pcr(uint32(container.MeasurementPCRDefault)); !bytes.Equal(got, before) {
			t.Fatalf("PCR = %x, want it unextended at %x", got, before)
		}
		if n := len(rt.log.Entries()); n != 0 {
			t.Fatalf("a refused launch left %d log entries", n)
		}
		if n := len(base.runSpecs); n != 0 {
			t.Fatalf("%d containers started, want 0", n)
		}
	})

	t.Run("UnloggedExtendIsRefused", func(t *testing.T) {
		tpm := newFakeHostTPM()
		rogue := []byte("an extend the node measurement log never recorded")
		// The reference values admit the launch register both before and
		// after the rogue extend: the launch is appraised (and starts) on
		// the clean value, and at Attest the baseline still passes, so only
		// the launch-log replay can catch the unlogged extend.
		rt, _ := newAttestingTestRuntimeDigests(t, tpm, []attestationtest.PCRDigest{
			{Index: 7, Hash: crypto.SHA256, Value: zero},
			{Index: uint32(container.MeasurementPCRDefault), Hash: crypto.SHA256, Value: launched},
			{Index: uint32(container.MeasurementPCRDefault), Hash: crypto.SHA256, Value: expectedExtend(launched, rogue)},
		})
		if _, err := rt.Run(t.Context(), spec); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if err := tpm.ExtendPCR(container.MeasurementPCRDefault, container.DefaultMeasurementBank, rogue); err != nil {
			t.Fatal(err)
		}

		_, err := rt.Attest(t.Context(), spec, "container-1")
		var appraisal *container.HostAppraisalError
		if !errors.As(err, &appraisal) {
			t.Fatalf("expected *HostAppraisalError, got %T (%v)", err, err)
		}
		if !appraisal.CryptographicFailure || !errors.Is(err, container.ErrPCRMismatch) {
			t.Fatalf("an unexplained launch register is a forged PCR, got %v", err)
		}
		var logFailure bool
		for _, failure := range appraisal.Failures {
			if failure.Check == "launch-log" {
				logFailure = true
			}
		}
		if !logFailure {
			t.Fatalf("expected a launch-log failure, got %+v", appraisal.Failures)
		}
	})
}

// measuredTestPolicy is the policy a measured launch of spec runs under.
func measuredTestPolicy(spec *container.ContainerSpec, allowUnsigned string) container.LaunchPolicy {
	return container.LaunchPolicy{
		TrustLevel:      container.TrustLevelMeasured,
		MeasurementPCR:  spec.EffectiveMeasurementPCR(),
		MeasurementBank: spec.EffectiveMeasurementBank(),
		AllowUnsigned:   allowUnsigned,
	}
}
