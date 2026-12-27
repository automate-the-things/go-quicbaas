package orchestration

import (
	"bytes"
	"crypto"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
)

// chainMeasurementLog returns a copy of entries numbered from 0 and chained
// as a node's log chains them, for fixtures; it does not judge the entries.
func chainMeasurementLog(entries []MeasurementLogEntry) []MeasurementLogEntry {
	out := make([]MeasurementLogEntry, len(entries))
	prev := make([]byte, sha256.Size)
	for i, e := range entries {
		e.Sequence = uint64(i)
		e.Measurement = append([]byte(nil), e.Measurement...)
		e.Base = append([]byte(nil), e.Base...)
		chain := chainDigest(prev, &e)
		e.Chain = hex.EncodeToString(chain)
		out[i] = e
		prev = chain
	}
	return out
}

func measuredTestSpec(label string) *ContainerSpec {
	return &ContainerSpec{
		Image:           "alpine@" + testDigest,
		TrustLevel:      TrustLevelMeasured,
		ImageSignature:  testImageSignature(),
		TrustLabel:      label,
		ReferenceValues: "golden",
	}
}

func TestLaunchPolicyDigest(t *testing.T) {
	base := measuredTestSpec("prod")
	baseDigest, err := LaunchPolicyDigest(base)
	if err != nil {
		t.Fatalf("LaunchPolicyDigest: %v", err)
	}
	if !strings.HasPrefix(baseDigest, "sha256:") || len(baseDigest) != len("sha256:")+2*sha256.Size {
		t.Fatalf("policy digest %q is not a sha256 digest", baseDigest)
	}
	again, _ := LaunchPolicyDigest(measuredTestSpec("prod"))
	if again != baseDigest {
		t.Fatal("policy digest is not deterministic")
	}

	variants := map[string]*ContainerSpec{
		"DifferentLevel": {Image: base.Image, TrustLevel: TrustLevelAttested, TrustLabel: "prod", ReferenceValues: "golden"},
		"DifferentPCR":   {Image: base.Image, TrustLevel: TrustLevelMeasured, TrustLabel: "prod", ReferenceValues: "golden", MeasurementPCR: 12},
		"DifferentBank":  {Image: base.Image, TrustLevel: TrustLevelMeasured, TrustLabel: "prod", ReferenceValues: "golden", MeasurementBank: "sha384"},
	}
	baseMeasurement, err := LaunchMeasurement(base)
	if err != nil {
		t.Fatalf("LaunchMeasurement: %v", err)
	}
	for name, spec := range variants {
		t.Run(name, func(t *testing.T) {
			got, err := LaunchPolicyDigest(spec)
			if err != nil {
				t.Fatalf("LaunchPolicyDigest: %v", err)
			}
			if got == baseDigest {
				t.Fatalf("%s must change the policy digest", name)
			}
			measurement, err := LaunchMeasurement(spec)
			if err != nil {
				t.Fatalf("LaunchMeasurement: %v", err)
			}
			if bytes.Equal(measurement, baseMeasurement) {
				t.Fatalf("%s must change the launch measurement", name)
			}
		})
	}

	t.Run("MeasurementCarriesPolicyDigest", func(t *testing.T) {
		if !bytes.Contains(baseMeasurement, []byte(baseDigest)) {
			t.Fatal("the launch measurement must bind the policy digest")
		}
	})

	t.Run("NilSpecRejected", func(t *testing.T) {
		if _, err := LaunchPolicyDigest(nil); err == nil {
			t.Fatal("expected an error for a nil spec")
		}
	})
}

func TestTPMAttestingRuntime_MeasurementLog(t *testing.T) {
	reference := map[uint32][]byte{7: make([]byte, sha256.Size)}

	t.Run("EachMeasuredLaunchIsLoggedAndReplays", func(t *testing.T) {
		specs := []*ContainerSpec{measuredTestSpec("a"), measuredTestSpec("b"), measuredTestSpec("c")}
		// Each launch is appraised on the launch register it just extended,
		// so the reference values admit the register after every launch.
		digests := []attestationtest.PCRDigest{{Index: 7, Hash: crypto.SHA256, Value: make([]byte, sha256.Size)}}
		register := make([]byte, sha256.Size)
		for _, spec := range specs {
			measurement, err := LaunchMeasurement(spec)
			if err != nil {
				t.Fatalf("LaunchMeasurement: %v", err)
			}
			register = expectedExtend(register, measurement)
			digests = append(digests, attestationtest.PCRDigest{Index: uint32(MeasurementPCRDefault), Hash: crypto.SHA256, Value: register})
			// The Verifier approves each launch before its extend by the
			// launch's from-reset value.
			digests = append(digests, attestationtest.PCRDigest{Index: uint32(MeasurementPCRDefault), Hash: crypto.SHA256,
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
		if anchor := entries[0]; anchor.Kind != MeasurementLogAnchor || anchor.PCR != MeasurementPCRDefault ||
			!bytes.Equal(anchor.Base, make([]byte, sha256.Size)) {
			t.Fatalf("entry 0 = %+v, want the zero anchor of the application PCR", anchor)
		}
		for i, spec := range specs {
			e := entries[i+1]
			i := i + 1
			configDigest, _ := ContainerConfigDigest(spec)
			policyDigest, _ := LaunchPolicyDigest(spec)
			measurement, _ := LaunchMeasurement(spec)
			if e.Sequence != uint64(i) || e.ImageDigest != testDigest ||
				e.ConfigDigest != configDigest || e.PolicyDigest != policyDigest ||
				e.TrustLabel != spec.TrustLabel || e.PCR != MeasurementPCRDefault ||
				e.Bank != DefaultMeasurementBank || !bytes.Equal(e.Measurement, measurement) {
				t.Fatalf("entry %d = %+v does not record the launch", i, e)
			}
		}

		got, err := ReplayMeasurementLog(entries, MeasurementPCRDefault, DefaultMeasurementBank)
		if err != nil {
			t.Fatalf("ReplayMeasurementLog: %v", err)
		}
		if want := tpm.pcr(uint32(MeasurementPCRDefault)); !bytes.Equal(got, want) {
			t.Fatalf("replay = %x, PCR holds %x", got, want)
		}
	})

	t.Run("FailedExtendLeavesNoEntry", func(t *testing.T) {
		tpm := newFakeHostTPM()
		tpm.extendErr = errors.New("pcr locked")
		rt, base := newAttestingTestRuntime(t, tpm, reference)

		if _, err := rt.Run(t.Context(), measuredTestSpec("a")); !errors.Is(err, ErrMeasurementFailed) {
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
		spec.TrustLevel = TrustLevelAttested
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
		spec := measuredTestSpec(label)
		if _, err := log.record(launchEntry(t, spec, measuredTestPolicy(spec, "")), func() ([]byte, error) { return make([]byte, sha256.Size), nil }, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	entries := log.Entries()
	if err := VerifyMeasurementLog(entries); err != nil {
		t.Fatalf("VerifyMeasurementLog: %v", err)
	}

	tamper := map[string]func([]MeasurementLogEntry) []MeasurementLogEntry{
		"AlteredMeasurement": func(e []MeasurementLogEntry) []MeasurementLogEntry { e[1].Measurement[0] ^= 0xFF; return e },
		"AlteredPolicy":      func(e []MeasurementLogEntry) []MeasurementLogEntry { e[0].PolicyDigest = "sha256:00"; return e },
		"DroppedEntry":       func(e []MeasurementLogEntry) []MeasurementLogEntry { return append(e[:1], e[2:]...) },
		"Reordered":          func(e []MeasurementLogEntry) []MeasurementLogEntry { e[0], e[1] = e[1], e[0]; return e },
	}
	for name, mutate := range tamper {
		t.Run(name, func(t *testing.T) {
			forged := mutate(log.Entries())
			var logErr *MeasurementLogError
			if err := VerifyMeasurementLog(forged); !errors.As(err, &logErr) {
				t.Fatalf("expected *MeasurementLogError, got %v", err)
			}
			if _, err := ReplayMeasurementLog(forged, MeasurementPCRDefault, DefaultMeasurementBank); err == nil {
				t.Fatal("replay must refuse a forged log")
			}
		})
	}

	t.Run("EntriesAreCopies", func(t *testing.T) {
		copied := log.Entries()
		copied[1].Measurement[0] ^= 0xFF
		if err := VerifyMeasurementLog(log.Entries()); err != nil {
			t.Fatalf("mutating a returned entry changed the log: %v", err)
		}
	})

	t.Run("ReplaySkipsOtherRegistersAndRejectsUnknownBank", func(t *testing.T) {
		got, err := ReplayMeasurementLog(entries, 12, DefaultMeasurementBank)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, make([]byte, sha256.Size)) {
			t.Fatal("a register no entry names replays to zero")
		}
		if _, err := ReplayMeasurementLog(entries, MeasurementPCRDefault, "sha1"); err == nil {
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
		late.appendLocked(MeasurementLogEntry{
			Kind: MeasurementLogAnchor, Base: make([]byte, sha256.Size),
			PCR: MeasurementPCRDefault, Bank: DefaultMeasurementBank,
		})
		late.mu.Unlock()
		var logErr *MeasurementLogError
		if _, err := ReplayMeasurementLog(late.Entries(), MeasurementPCRDefault, DefaultMeasurementBank); !errors.As(err, &logErr) {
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
	measurement, err := LaunchMeasurement(spec)
	if err != nil {
		t.Fatalf("LaunchMeasurement: %v", err)
	}
	zero := make([]byte, sha256.Size)
	launched := expectedExtend(zero, measurement)

	t.Run("LoggedLaunchReplays", func(t *testing.T) {
		tpm := newFakeHostTPM()
		rt, _ := newAttestingTestRuntime(t, tpm, map[uint32][]byte{
			7:                             zero,
			uint32(MeasurementPCRDefault): launched,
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
		replayed, err := ReplayMeasurementLog(evidence.MeasurementLog, MeasurementPCRDefault, evidence.PCRBank)
		if err != nil {
			t.Fatalf("ReplayMeasurementLog: %v", err)
		}
		if !bytes.Equal(replayed, evidence.PCRs[uint32(MeasurementPCRDefault)]) {
			t.Fatal("the evidence's log must replay to its quoted launch PCR")
		}
	})

	t.Run("RegisterNotAtResetIsRefused", func(t *testing.T) {
		// A node agent that finds the application PCR already extended, with
		// no stored log that replays to it, refuses the launch before any
		// extend: the log only anchors at the reset value.
		tpm := newFakeHostTPM()
		before := bytes.Repeat([]byte{0x5A}, sha256.Size)
		tpm.setPCR(uint32(MeasurementPCRDefault), before)
		// The reference approves the launch's from-reset value too, so the
		// launch passes the Verifier's pre-extend approval and reaches the
		// register check.
		rt, base := newAttestingTestRuntimeDigests(t, tpm, []attestationtest.PCRDigest{
			{Index: 7, Hash: crypto.SHA256, Value: zero},
			{Index: uint32(MeasurementPCRDefault), Hash: crypto.SHA256, Value: expectedExtend(before, measurement)},
			{Index: uint32(MeasurementPCRDefault), Hash: crypto.SHA256, Value: expectedExtend(zero, measurement)},
		})
		_, err := rt.Run(t.Context(), spec)
		if !errors.Is(err, ErrMeasurementFailed) || !errors.Is(err, ErrMeasurementRegisterNotReset) {
			t.Fatalf("Run = %v, want ErrMeasurementFailed and ErrMeasurementRegisterNotReset", err)
		}
		if got := tpm.pcr(uint32(MeasurementPCRDefault)); !bytes.Equal(got, before) {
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
			{Index: uint32(MeasurementPCRDefault), Hash: crypto.SHA256, Value: launched},
			{Index: uint32(MeasurementPCRDefault), Hash: crypto.SHA256, Value: expectedExtend(launched, rogue)},
		})
		if _, err := rt.Run(t.Context(), spec); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if err := tpm.ExtendPCR(MeasurementPCRDefault, DefaultMeasurementBank, rogue); err != nil {
			t.Fatal(err)
		}

		_, err := rt.Attest(t.Context(), spec, "container-1")
		var appraisal *HostAppraisalError
		if !errors.As(err, &appraisal) {
			t.Fatalf("expected *HostAppraisalError, got %T (%v)", err, err)
		}
		if !appraisal.CryptographicFailure || !errors.Is(err, ErrPCRMismatch) {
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

// launchEntry builds the log entry a measured launch of spec under policy
// records: its measurement and policy digest are the real ones, so the
// entry replays.
func launchEntry(t *testing.T, spec *ContainerSpec, policy LaunchPolicy) MeasurementLogEntry {
	t.Helper()
	measurement, err := LaunchMeasurementUnder(spec, policy)
	if err != nil {
		t.Fatalf("LaunchMeasurementUnder: %v", err)
	}
	configDigest, err := ContainerConfigDigest(spec)
	if err != nil {
		t.Fatalf("ContainerConfigDigest: %v", err)
	}
	return MeasurementLogEntry{
		Kind:          MeasurementLogLaunch,
		Image:         spec.Image,
		ImageDigest:   spec.ResolvedImageDigest(),
		ConfigDigest:  configDigest,
		PolicyDigest:  policy.Digest(),
		TrustLabel:    spec.TrustLabel,
		AllowUnsigned: policy.AllowUnsigned,
		PCR:           policy.MeasurementPCR,
		Bank:          policy.MeasurementBank,
		Measurement:   measurement,
	}
}

// measuredTestPolicy is the policy a measured launch of spec runs under.
func measuredTestPolicy(spec *ContainerSpec, allowUnsigned string) LaunchPolicy {
	return LaunchPolicy{
		TrustLevel:      TrustLevelMeasured,
		MeasurementPCR:  spec.EffectiveMeasurementPCR(),
		MeasurementBank: spec.EffectiveMeasurementBank(),
		AllowUnsigned:   allowUnsigned,
	}
}

func TestReplayMeasurementLog_RefusesAlteredLaunchFields(t *testing.T) {
	spec := measuredTestSpec("granted")
	entry := launchEntry(t, spec, measuredTestPolicy(spec, "dev-grant"))

	if _, err := ReplayMeasurementLog(chainMeasurementLog([]MeasurementLogEntry{entry}), MeasurementPCRDefault, DefaultMeasurementBank); err != nil {
		t.Fatalf("an unaltered launch entry must replay: %v", err)
	}

	otherDigest := "sha256:" + strings.Repeat("ab", sha256.Size)
	alter := map[string]func(e *MeasurementLogEntry){
		"ClearedAllowUnsigned": func(e *MeasurementLogEntry) { e.AllowUnsigned = "" },
		"ChangedImageDigest":   func(e *MeasurementLogEntry) { e.ImageDigest = otherDigest },
		"ChangedConfigDigest":  func(e *MeasurementLogEntry) { e.ConfigDigest = otherDigest },
		"ChangedTrustLabel":    func(e *MeasurementLogEntry) { e.TrustLabel = "other" },
		"ChangedPolicyDigest":  func(e *MeasurementLogEntry) { e.PolicyDigest = otherDigest },
		"MeasurementMismatch":  func(e *MeasurementLogEntry) { e.Measurement = []byte("m1") },
		"EmptyImageDigest":     func(e *MeasurementLogEntry) { e.ImageDigest = "" },
		"EmptyConfigDigest":    func(e *MeasurementLogEntry) { e.ConfigDigest = "" },
	}
	for name, mutate := range alter {
		t.Run(name, func(t *testing.T) {
			forged := entry
			forged.Measurement = bytes.Clone(entry.Measurement)
			mutate(&forged)
			var logErr *MeasurementLogError
			_, err := ReplayMeasurementLog(chainMeasurementLog([]MeasurementLogEntry{forged}), MeasurementPCRDefault, DefaultMeasurementBank)
			if !errors.As(err, &logErr) {
				t.Fatalf("expected *MeasurementLogError, got %v", err)
			}
			if logErr.Sequence != 0 {
				t.Fatalf("error names sequence %d, want 0", logErr.Sequence)
			}
		})
	}

	t.Run("AnchorCarryingImageDigestIsRefused", func(t *testing.T) {
		anchor := MeasurementLogEntry{
			Kind: MeasurementLogAnchor, Base: make([]byte, sha256.Size),
			ImageDigest: testDigest,
			PCR:         MeasurementPCRDefault, Bank: DefaultMeasurementBank,
		}
		var logErr *MeasurementLogError
		_, err := ReplayMeasurementLog(chainMeasurementLog([]MeasurementLogEntry{anchor, entry}), MeasurementPCRDefault, DefaultMeasurementBank)
		if !errors.As(err, &logErr) {
			t.Fatalf("expected *MeasurementLogError, got %v", err)
		}
	})
}

// TestCheckLaunchEntry_RefusesAmbiguousFields: the measured record joins its
// fields with a zero byte, so a digest in a second spelling, or a field that
// holds a separator, would let one measurement stand for two launches. Every
// entry here carries the measurement its own fields produce and a right
// chain, so only the check of the field's form can refuse it.
func TestCheckLaunchEntry_RefusesAmbiguousFields(t *testing.T) {
	spec := measuredTestSpec("app")
	valid := launchEntry(t, spec, measuredTestPolicy(spec, ""))
	replay := func(e MeasurementLogEntry) error {
		e.Measurement = launchMeasurementRecord(e.ImageDigest, e.ConfigDigest, e.PolicyDigest, e.TrustLabel)
		_, err := ReplayMeasurementLog(chainMeasurementLog([]MeasurementLogEntry{valid, e}), MeasurementPCRDefault, DefaultMeasurementBank)
		return err
	}
	refused := func(t *testing.T, e MeasurementLogEntry, field string) {
		t.Helper()
		var logErr *MeasurementLogError
		if err := replay(e); !errors.As(err, &logErr) {
			t.Fatalf("expected *MeasurementLogError, got %v", err)
		}
		if logErr.Sequence != 1 || !strings.Contains(logErr.Reason, field) {
			t.Fatalf("refusal %q of entry %d must name %s of entry 1", logErr.Reason, logErr.Sequence, field)
		}
	}

	hex64 := strings.Repeat("ab", sha256.Size)
	digests := map[string]string{
		"NoAlgorithm":          hex64,
		"EmptyAlgorithm":       ":" + hex64,
		"UnknownAlgorithm":     "sha1:" + strings.Repeat("ab", 20),
		"UppercaseAlgorithm":   "SHA256:" + hex64,
		"UppercaseHex":         "sha256:" + strings.ToUpper(hex64),
		"OneUppercaseDigit":    "sha256:" + hex64[:63] + "B",
		"NotHex":               "sha256:" + hex64[:63] + "g",
		"NoHex":                "sha256:",
		"TooShort":             "sha256:" + hex64[:63],
		"TooLong":              "sha256:" + hex64 + "a",
		"SHA384LengthOfSHA256": "sha384:" + hex64,
		"SHA512LengthOfSHA384": "sha512:" + strings.Repeat("ab", 48),
		"SHA256LengthOfSHA512": "sha256:" + strings.Repeat("ab", 64),
		"LeadingSpace":         " sha256:" + hex64,
		"TrailingNewline":      "sha256:" + hex64 + "\n",
		"EmbeddedZeroByte":     "sha256:" + hex64[:63] + "\x00",
		"SecondField":          "sha256:" + hex64 + "\x00sha256:" + hex64,
	}
	for name, digest := range digests {
		t.Run("ImageDigest"+name, func(t *testing.T) {
			e := valid
			e.ImageDigest = digest
			refused(t, e, "image_digest")
		})
		t.Run("ConfigDigest"+name, func(t *testing.T) {
			e := valid
			e.ConfigDigest = digest
			refused(t, e, "config_digest")
		})
	}

	for name, label := range map[string]string{
		"ZeroByte": "app\x00", "Newline": "app\nother", "Tab": "\tapp", "Escape": "app\x1b[0m", "Delete": "app\x7f", "C1": "app\u0085",
	} {
		t.Run("TrustLabel"+name, func(t *testing.T) {
			e := valid
			e.TrustLabel = label
			refused(t, e, "trust_label")
		})
	}

	t.Run("StandsBeforeThePolicyDigest", func(t *testing.T) {
		e := valid
		e.PolicyDigest = "sha256:" + hex64
		e.ImageDigest = "sha256:" + strings.ToUpper(hex64)
		refused(t, e, "image_digest")
	})

	for name, digest := range map[string]string{
		"SHA256": "sha256:" + hex64, "SHA384": "sha384:" + strings.Repeat("0f", 48), "SHA512": "sha512:" + strings.Repeat("9a", 64),
	} {
		t.Run("Accepts"+name, func(t *testing.T) {
			e := valid
			e.ImageDigest, e.ConfigDigest, e.TrustLabel = digest, digest, "équipe / app"
			if err := replay(e); err != nil {
				t.Fatalf("a canonical digest and a printable label must replay: %v", err)
			}
		})
	}
}

// TestReplayMeasurementLog_RefusesANonZeroAnchor: a producer that drops a
// launch and re-anchors the register at the value after it would hide that
// launch's record while later launches still replay to the quoted PCR. Only
// a zero anchor is accepted.
func TestReplayMeasurementLog_RefusesANonZeroAnchor(t *testing.T) {
	a := measuredTestSpec("a")
	b := measuredTestSpec("b")
	entryA := launchEntry(t, a, measuredTestPolicy(a, ""))
	entryB := launchEntry(t, b, measuredTestPolicy(b, ""))
	zero := make([]byte, sha256.Size)

	full := chainMeasurementLog([]MeasurementLogEntry{
		{Kind: MeasurementLogAnchor, Base: zero, PCR: MeasurementPCRDefault, Bank: DefaultMeasurementBank},
		entryA, entryB,
	})
	if _, err := ReplayMeasurementLog(full, MeasurementPCRDefault, DefaultMeasurementBank); err != nil {
		t.Fatalf("a zero-anchored log must replay: %v", err)
	}

	truncated := chainMeasurementLog([]MeasurementLogEntry{
		{Kind: MeasurementLogAnchor, Base: expectedExtend(zero, entryA.Measurement), PCR: MeasurementPCRDefault, Bank: DefaultMeasurementBank},
		entryB,
	})
	var logErr *MeasurementLogError
	_, err := ReplayMeasurementLog(truncated, MeasurementPCRDefault, DefaultMeasurementBank)
	if !errors.As(err, &logErr) {
		t.Fatalf("expected *MeasurementLogError for a non-zero anchor, got %v", err)
	}
	if logErr.Sequence != 0 {
		t.Fatalf("error names sequence %d, want 0", logErr.Sequence)
	}
}
