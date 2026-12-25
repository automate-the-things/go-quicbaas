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
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// TestAppraiseQuoteServiceRequest_LaunchLog proves the embedded transport
// hands pcr_bank and every field of launch_log to the service.
func TestAppraiseQuoteServiceRequest_LaunchLog(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 11, 12, 345, time.UTC)
	got, err := appraiseQuoteServiceRequest(&attestationclient.AppraiseQuoteRequest{
		AKCertificatePEM: []byte("ak"), Quote: []byte("q"), Signature: []byte("s"), Nonce: []byte("n"),
		PCRs: map[uint32][]byte{7: {1}}, EventLog: []byte("log"), ReferenceValues: "golden", PCRBank: "sha256",
		LaunchLog: []attestationclient.MeasurementLogEntry{
			{Sequence: 1, Kind: "anchor", Base: []byte("base-1"), PCR: 23, Bank: "sha256", Measurement: []byte("m-1"), Chain: "chain-1"},
			{
				Sequence: 2, Kind: "launch", Base: []byte("base-2"), Image: "img", ImageDigest: "sha256:img",
				ConfigDigest: "sha256:cfg", PolicyDigest: "sha256:pol", TrustLabel: "trusted", AllowUnsigned: "no",
				PCR: 16, Bank: "sha384", Measurement: []byte("m-2"), RecordedAt: at.Format(time.RFC3339Nano), Chain: "chain-2",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Quote) != "q" || string(got.EventLog) != "log" || got.ReferenceValues != "golden" || len(got.PCRs[7]) != 1 || got.PCRBank != "sha256" {
		t.Fatalf("request = %+v", got)
	}
	want := []orchestration.MeasurementLogEntry{
		{Sequence: 1, Kind: "anchor", Base: []byte("base-1"), PCR: 23, Bank: "sha256", Measurement: []byte("m-1"), Chain: "chain-1"},
		{
			Sequence: 2, Kind: "launch", Base: []byte("base-2"), Image: "img", ImageDigest: "sha256:img",
			ConfigDigest: "sha256:cfg", PolicyDigest: "sha256:pol", TrustLabel: "trusted", AllowUnsigned: "no",
			PCR: 16, Bank: "sha384", Measurement: []byte("m-2"), RecordedAt: at, Chain: "chain-2",
		},
	}
	if !reflect.DeepEqual(got.LaunchLog, want) {
		t.Fatalf("LaunchLog = %+v, want %+v", got.LaunchLog, want)
	}
}

// TestAppraiseQuoteServiceRequest_EmptyLog proves an empty log is nil.
func TestAppraiseQuoteServiceRequest_EmptyLog(t *testing.T) {
	got, err := appraiseQuoteServiceRequest(&attestationclient.AppraiseQuoteRequest{
		ReferenceValues: "golden", LaunchLog: []attestationclient.MeasurementLogEntry{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.LaunchLog != nil {
		t.Fatalf("LaunchLog = %#v, want nil", got.LaunchLog)
	}
}

// TestAppraiseQuoteServiceRequest_BadRecordedAt proves a time that does not
// parse is an error.
func TestAppraiseQuoteServiceRequest_BadRecordedAt(t *testing.T) {
	_, err := appraiseQuoteServiceRequest(&attestationclient.AppraiseQuoteRequest{
		ReferenceValues: "golden",
		LaunchLog:       []attestationclient.MeasurementLogEntry{{Sequence: 1, Kind: "launch", RecordedAt: "yesterday"}},
	})
	if !sdkerrors.IsInvalidInput(err) {
		t.Fatalf("err = %v, want invalid input", err)
	}
}
