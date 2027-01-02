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

package measurementlogtest

import (
	"crypto/sha256"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// LaunchPCR and LaunchBank name the register RepeatedLaunch measures into.
const (
	LaunchPCR  = 16
	LaunchBank = "sha256"
)

// RepeatedLaunch is the log of a node that launched one image twice. approved
// is the register after the first launch, the value a signed reference lists;
// quoted is the register after both. quoted differs from approved, so
// evidence quoting it verifies only when the log is appraised with it.
func RepeatedLaunch() (log []orchestration.MeasurementLogEntry, approved, quoted []byte, err error) {
	spec := &orchestration.ContainerSpec{
		Image:      "alpine@sha256:" + strings.Repeat("01", sha256.Size),
		TrustLevel: orchestration.TrustLevelMeasured,
		TrustLabel: "launch-log",
	}
	policy := orchestration.LaunchPolicy{
		TrustLevel:      orchestration.TrustLevelMeasured,
		MeasurementPCR:  LaunchPCR,
		MeasurementBank: LaunchBank,
	}
	measurement, err := orchestration.LaunchMeasurementUnder(spec, policy)
	if err != nil {
		return nil, nil, nil, err
	}
	configDigest, err := orchestration.ContainerConfigDigest(spec)
	if err != nil {
		return nil, nil, nil, err
	}
	launch := orchestration.MeasurementLogEntry{
		Kind: orchestration.MeasurementLogLaunch, Image: spec.Image, ImageDigest: spec.ResolvedImageDigest(),
		ConfigDigest: configDigest, PolicyDigest: policy.Digest(), TrustLabel: spec.TrustLabel,
		PCR: LaunchPCR, Bank: LaunchBank, Measurement: measurement,
		RecordedAt: time.Date(2026, 12, 1, 9, 30, 0, 5, time.UTC),
	}
	zero := make([]byte, sha256.Size)
	log = ChainMeasurementLog([]orchestration.MeasurementLogEntry{
		{Kind: orchestration.MeasurementLogAnchor, Base: zero, PCR: LaunchPCR, Bank: LaunchBank},
		launch, launch,
	})
	approved = extend(zero, measurement)
	return log, approved, extend(approved, measurement), nil
}

// extend is the register after extending the digest of data into it.
func extend(register, data []byte) []byte {
	digest := sha256.Sum256(data)
	next := sha256.Sum256(append(append([]byte(nil), register...), digest[:]...))
	return next[:]
}
