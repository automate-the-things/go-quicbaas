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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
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
		chain := MeasurementChainDigest(prev, &e)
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
