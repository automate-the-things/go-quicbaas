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

package grpc

import (
	"context"
	"crypto/x509"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration/measurementlogtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestServer_AttestationAppraiseQuoteLaunchLog proves the launch log and PCR bank reach
// the real Verifier: a register two approved launches extended verifies with
// the log, and neither without it nor under another bank.
func TestServer_AttestationAppraiseQuoteLaunchLog(t *testing.T) {
	srv, mockSvc := createTestServerWithMockService(t)
	mockSvc.AttestationSvc = service.NewAttestationService(nil, nil, service.WithAttestationStore(attestationtest.NewMemoryStore()))
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	akCA, err := attestationtest.NewAuthority("AK CA")
	require.NoError(t, err)
	rvCA, err := attestationtest.NewAuthority("RV CA")
	require.NoError(t, err)
	cert, key, err := attestationtest.SignerUnder(rvCA)
	require.NoError(t, err)
	ak, err := attestationtest.IssueAttestationKey(akCA, true)
	require.NoError(t, err)
	log, approved, quoted, err := measurementlogtest.RepeatedLaunch()
	require.NoError(t, err)
	corim, err := attestationtest.SignCoRIM(map[uint32][]byte{measurementlogtest.LaunchPCR: approved}, key, []*x509.Certificate{cert})
	require.NoError(t, err)
	_, err = srv.PutEndorsement(ctx, &pb.PutEndorsementRequest{Name: "ak-ca", Kind: "ak-root", CertificatePem: akCA.CertificatePEM()})
	require.NoError(t, err)
	_, err = srv.PutEndorsement(ctx, &pb.PutEndorsementRequest{Name: "rv-ca", Kind: "reference-signer", CertificatePem: rvCA.CertificatePEM()})
	require.NoError(t, err)
	_, err = srv.PutReferenceValues(ctx, &pb.PutReferenceValuesRequest{Name: "golden", SignedCorim: corim})
	require.NoError(t, err)
	pcrs := map[uint32][]byte{measurementlogtest.LaunchPCR: quoted}
	quote, err := attestationtest.SignQuote(ak, pcrs, []byte("nonce"))
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		bank     string
		log      []*pb.MeasurementLogEntry
		verified bool
	}{
		"WithLog":     {bank: measurementlogtest.LaunchBank, log: measurementLogToProto(log), verified: true},
		"WithoutLog":  {bank: measurementlogtest.LaunchBank},
		"AnotherBank": {bank: "sha384", log: measurementLogToProto(log)},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := srv.AppraiseQuote(ctx, &pb.AppraiseQuoteRequest{
				AkCertificatePem: ak.CertificatePEM(), Quote: quote.Attest, Signature: quote.Signature,
				Nonce: []byte("nonce"), Pcrs: pcrs, ReferenceValues: "golden", PcrBank: tc.bank, LaunchLog: tc.log,
			})
			require.NoError(t, err)
			assert.Equal(t, tc.verified, result.Verified, "%v", result.Checks)
		})
	}

	t.Run("InvalidTimeIsRefused", func(t *testing.T) {
		_, err := srv.AppraiseQuote(ctx, &pb.AppraiseQuoteRequest{ReferenceValues: "golden",
			LaunchLog: []*pb.MeasurementLogEntry{{RecordedAt: &timestamppb.Timestamp{Seconds: math.MaxInt64}}}})
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
	})
}

// TestAttestationMeasurementLogFromProto proves every entry field survives the round
// trip, and that an empty log is no log.
func TestAttestationMeasurementLogFromProto(t *testing.T) {
	log, _, _, err := measurementlogtest.RepeatedLaunch()
	require.NoError(t, err)
	log[1].AllowUnsigned = "grant-1"
	got, err := measurementLogFromProto(measurementLogToProto(log))
	require.NoError(t, err)
	assert.Equal(t, log, got)

	got, err = measurementLogFromProto([]*pb.MeasurementLogEntry{})
	require.NoError(t, err)
	assert.Nil(t, got)
}
