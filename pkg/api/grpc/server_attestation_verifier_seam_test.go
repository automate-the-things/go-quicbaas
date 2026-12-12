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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// grpcSeamVerifier is an injected service.AttestationVerifier that answers
// with canned values and records the verb and tenant of every call.
type grpcSeamVerifier struct {
	mu      sync.Mutex
	verbs   []string
	tenants []string
	names   []string
}

var _ service.AttestationVerifier = (*grpcSeamVerifier)(nil)

func (f *grpcSeamVerifier) record(ctx context.Context, verb, name string) {
	tenant, _ := tenantctx.Lookup(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verbs = append(f.verbs, verb)
	f.tenants = append(f.tenants, tenant)
	f.names = append(f.names, name)
}

func (f *grpcSeamVerifier) PutEndorsement(ctx context.Context, req *service.PutEndorsementRequest) (*service.Endorsement, error) {
	f.record(ctx, "PutEndorsement", req.Name)
	return &service.Endorsement{Name: req.Name, Kind: service.EndorsementReferenceSigner, PublicKeyPEM: []byte("injected-key")}, nil
}

func (f *grpcSeamVerifier) ListEndorsements(ctx context.Context, _ *service.ListEndorsementsRequest) (*service.ListEndorsementsResponse, error) {
	f.record(ctx, "ListEndorsements", "")
	return &service.ListEndorsementsResponse{}, nil
}

func (f *grpcSeamVerifier) DeleteEndorsement(ctx context.Context, req *service.DeleteEndorsementRequest) error {
	f.record(ctx, "DeleteEndorsement", req.Name)
	return nil
}

func (f *grpcSeamVerifier) PutReferenceValues(ctx context.Context, req *service.PutReferenceValuesRequest) (*service.ReferenceValues, error) {
	f.record(ctx, "PutReferenceValues", req.Name)
	return &service.ReferenceValues{Name: req.Name}, nil
}

func (f *grpcSeamVerifier) GetReferenceValues(ctx context.Context, req *service.GetReferenceValuesRequest) (*service.ReferenceValues, error) {
	f.record(ctx, "GetReferenceValues", req.Name)
	return &service.ReferenceValues{Name: req.Name}, nil
}

func (f *grpcSeamVerifier) ListReferenceValues(ctx context.Context) (*service.ListReferenceValuesResponse, error) {
	f.record(ctx, "ListReferenceValues", "")
	return &service.ListReferenceValuesResponse{ReferenceValues: []*service.ReferenceValues{
		{Name: "injected-golden", ManifestID: "injected-manifest"},
	}}, nil
}

func (f *grpcSeamVerifier) DeleteReferenceValues(ctx context.Context, req *service.DeleteReferenceValuesRequest) error {
	f.record(ctx, "DeleteReferenceValues", req.Name)
	return nil
}

func (f *grpcSeamVerifier) AppraiseQuote(ctx context.Context, req *service.AppraiseQuoteRequest) (*service.AttestationResult, error) {
	f.record(ctx, "AppraiseQuote", req.ReferenceValues)
	return &service.AttestationResult{Verified: true, ReferenceValues: req.ReferenceValues, Signer: "injected-signer"}, nil
}

// TestServer_AttestationVerifierInjected proves the Verifier RPCs answer
// from an injected verifier, with no store configured.
func TestServer_AttestationVerifierInjected(t *testing.T) {
	srv, mockSvc := createTestServerWithMockService(t)
	fake := &grpcSeamVerifier{}
	mockSvc.AttestationSvc = service.NewAttestationService(nil, nil, service.WithAttestationVerifier(fake))
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	result, err := srv.AppraiseQuote(ctx, &pb.AppraiseQuoteRequest{AkCertificatePem: []byte("x"), ReferenceValues: "golden"})
	require.NoError(t, err)
	assert.True(t, result.Verified)
	assert.Equal(t, "golden", result.ReferenceValues)
	assert.Equal(t, "injected-signer", result.Signer)

	// The service checks the endorsement's shape before the hand-off: a
	// reference-signer with no public key is invalid and never delegated.
	_, err = srv.PutEndorsement(ctx, &pb.PutEndorsementRequest{Name: "anchor", Kind: "reference-signer"})
	require.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	e, err := srv.PutEndorsement(ctx, &pb.PutEndorsementRequest{Name: "anchor", Kind: "reference-signer", PublicKeyPem: keyPEM})
	require.NoError(t, err)
	assert.Equal(t, "anchor", e.Name)
	assert.Equal(t, []byte("injected-key"), e.PublicKeyPem)

	listed, err := srv.ListReferenceValues(ctx, &pb.ListReferenceValuesRequest{})
	require.NoError(t, err)
	require.Len(t, listed.ReferenceValues, 1)
	assert.Equal(t, "injected-golden", listed.ReferenceValues[0].Name)
	assert.Equal(t, "injected-manifest", listed.ReferenceValues[0].ManifestId)

	fake.mu.Lock()
	defer fake.mu.Unlock()
	assert.Equal(t, []string{"AppraiseQuote", "PutEndorsement", "ListReferenceValues"}, fake.verbs)
	assert.Equal(t, []string{"acme", "acme", "acme"}, fake.tenants)
	assert.Equal(t, []string{"golden", "anchor", ""}, fake.names)
}
