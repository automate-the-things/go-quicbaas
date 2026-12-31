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

package embedded

import (
	"reflect"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	attestationclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/attestation"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// TestAttestationServiceMeasurementLog proves every leaf log field reaches the service
// type, an empty log is no log, and a malformed time is refused.
func TestAttestationServiceMeasurementLog(t *testing.T) {
	got, err := serviceMeasurementLog([]attestationclient.MeasurementLogEntry{
		{Kind: "anchor", Base: []byte{0}, PCR: 16, Bank: "sha256", Chain: "c0"},
		{
			Sequence: 1, Kind: "launch", Image: "alpine", ImageDigest: "id", ConfigDigest: "cd", PolicyDigest: "pd",
			TrustLabel: "tl", AllowUnsigned: "grant", PCR: 16, Bank: "sha256", Measurement: []byte{1},
			RecordedAt: "2026-10-01T12:00:00Z", Chain: "c1",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []orchestration.MeasurementLogEntry{
		{Kind: "anchor", Base: []byte{0}, PCR: 16, Bank: "sha256", Chain: "c0"},
		{
			Sequence: 1, Kind: "launch", Image: "alpine", ImageDigest: "id", ConfigDigest: "cd", PolicyDigest: "pd",
			TrustLabel: "tl", AllowUnsigned: "grant", PCR: 16, Bank: "sha256", Measurement: []byte{1},
			RecordedAt: time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC), Chain: "c1",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("log = %+v, want %+v", got, want)
	}

	if got, err := serviceMeasurementLog([]attestationclient.MeasurementLogEntry{}); err != nil || got != nil {
		t.Fatalf("empty log = %v, %v, want nil", got, err)
	}
	if _, err := serviceMeasurementLog([]attestationclient.MeasurementLogEntry{{RecordedAt: "yesterday"}}); !errors.IsInvalidInput(err) {
		t.Fatalf("malformed time = %v, want invalid input", err)
	}
}
