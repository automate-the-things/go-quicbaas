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
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	attestationclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/attestation"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// appraiseRecorder records the appraisal request that reaches the service.
type appraiseRecorder struct {
	service.AttestationService

	got *service.AppraiseQuoteRequest
}

func (a *appraiseRecorder) AppraiseQuote(_ context.Context, req *service.AppraiseQuoteRequest) (*service.AttestationResult, error) {
	a.got = req
	return &service.AttestationResult{}, nil
}

// TestTransport_AttestationAppraiseQuoteLaunchLog proves the bank and the log
// reach the service, and a malformed log is refused before it.
func TestTransport_AttestationAppraiseQuoteLaunchLog(t *testing.T) {
	rec := &appraiseRecorder{}
	tr := newAttestationTransport(t, rec)
	req := &attestationclient.AppraiseQuoteRequest{
		PCRBank:   "sha256",
		LaunchLog: []attestationclient.MeasurementLogEntry{{Kind: "anchor", PCR: 16, Bank: "sha256", Chain: "c0"}},
	}
	if _, err := tr.Request(context.Background(), attestationService, "AppraiseQuote", req); err != nil {
		t.Fatal(err)
	}
	want := []orchestration.MeasurementLogEntry{{Kind: "anchor", PCR: 16, Bank: "sha256", Chain: "c0"}}
	if rec.got == nil || rec.got.PCRBank != "sha256" || !reflect.DeepEqual(rec.got.LaunchLog, want) {
		t.Fatalf("service received %+v, want bank sha256 and log %+v", rec.got, want)
	}

	rec.got = nil
	req.LaunchLog[0].RecordedAt = "yesterday"
	if _, err := tr.Request(context.Background(), attestationService, "AppraiseQuote", req); err == nil {
		t.Fatal("a malformed log must be refused")
	}
	if rec.got != nil {
		t.Fatal("a refused log must not reach the service")
	}
}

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
