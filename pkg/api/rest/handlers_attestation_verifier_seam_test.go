//go:build rest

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

package rest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// restSeamVerifier is an injected service.AttestationVerifier that answers
// with canned values and records the verb and tenant of every call.
type restSeamVerifier struct {
	mu      sync.Mutex
	verbs   []string
	tenants []string
	names   []string
}

var _ service.AttestationVerifier = (*restSeamVerifier)(nil)

func (f *restSeamVerifier) record(ctx context.Context, verb, name string) {
	tenant, _ := tenantctx.Lookup(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verbs = append(f.verbs, verb)
	f.tenants = append(f.tenants, tenant)
	f.names = append(f.names, name)
}

func (f *restSeamVerifier) PutEndorsement(ctx context.Context, req *service.PutEndorsementRequest) (*service.Endorsement, error) {
	f.record(ctx, "PutEndorsement", req.Name)
	return &service.Endorsement{Name: req.Name, Kind: service.EndorsementReferenceSigner, PublicKeyPEM: []byte("injected-key")}, nil
}

func (f *restSeamVerifier) ListEndorsements(ctx context.Context, _ *service.ListEndorsementsRequest) (*service.ListEndorsementsResponse, error) {
	f.record(ctx, "ListEndorsements", "")
	return &service.ListEndorsementsResponse{}, nil
}

func (f *restSeamVerifier) DeleteEndorsement(ctx context.Context, req *service.DeleteEndorsementRequest) error {
	f.record(ctx, "DeleteEndorsement", req.Name)
	return nil
}

func (f *restSeamVerifier) PutReferenceValues(ctx context.Context, req *service.PutReferenceValuesRequest) (*service.ReferenceValues, error) {
	f.record(ctx, "PutReferenceValues", req.Name)
	return &service.ReferenceValues{Name: req.Name}, nil
}

func (f *restSeamVerifier) GetReferenceValues(ctx context.Context, req *service.GetReferenceValuesRequest) (*service.ReferenceValues, error) {
	f.record(ctx, "GetReferenceValues", req.Name)
	return &service.ReferenceValues{Name: req.Name}, nil
}

func (f *restSeamVerifier) ListReferenceValues(ctx context.Context) (*service.ListReferenceValuesResponse, error) {
	f.record(ctx, "ListReferenceValues", "")
	return &service.ListReferenceValuesResponse{ReferenceValues: []*service.ReferenceValues{
		{Name: "injected-golden", ManifestID: "injected-manifest"},
	}}, nil
}

func (f *restSeamVerifier) DeleteReferenceValues(ctx context.Context, req *service.DeleteReferenceValuesRequest) error {
	f.record(ctx, "DeleteReferenceValues", req.Name)
	return nil
}

func (f *restSeamVerifier) AppraiseQuote(ctx context.Context, req *service.AppraiseQuoteRequest) (*service.AttestationResult, error) {
	f.record(ctx, "AppraiseQuote", req.ReferenceValues)
	return &service.AttestationResult{Verified: true, ReferenceValues: req.ReferenceValues, Signer: "injected-signer"}, nil
}

// TestAttestationVerifierREST_InjectedVerifier proves the Verifier routes
// answer from an injected verifier, with no store configured.
// restSeamPublicKeyPEM returns a fresh PEM-encoded P-256 public key, the
// shape a reference-signer endorsement must carry.
func restSeamPublicKeyPEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

func TestAttestationVerifierREST_InjectedVerifier(t *testing.T) {
	fake := &restSeamVerifier{}
	h := verifierRouter(t, service.NewAttestationService(nil, nil, service.WithAttestationVerifier(fake)))

	w := serveJSON(t, h, http.MethodPost, "/api/v1/attestation/appraise-quote",
		&service.AppraiseQuoteRequest{AKCertificatePEM: []byte("x"), ReferenceValues: "golden"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var result service.AttestationResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.True(t, result.Verified)
	assert.Equal(t, "golden", result.ReferenceValues)
	assert.Equal(t, "injected-signer", result.Signer)

	w = serveJSON(t, h, http.MethodPut, "/api/v1/attestation/endorsements/anchor",
		&service.PutEndorsementRequest{Kind: service.EndorsementReferenceSigner, PublicKeyPEM: restSeamPublicKeyPEM(t)})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var e service.Endorsement
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &e))
	assert.Equal(t, "anchor", e.Name)
	assert.Equal(t, []byte("injected-key"), e.PublicKeyPEM)

	w = serveJSON(t, h, http.MethodGet, "/api/v1/attestation/reference-values", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var listed service.ListReferenceValuesResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listed))
	require.Len(t, listed.ReferenceValues, 1)
	assert.Equal(t, "injected-golden", listed.ReferenceValues[0].Name)
	assert.Equal(t, "injected-manifest", listed.ReferenceValues[0].ManifestID)

	fake.mu.Lock()
	defer fake.mu.Unlock()
	assert.Equal(t, []string{"AppraiseQuote", "PutEndorsement", "ListReferenceValues"}, fake.verbs)
	assert.Equal(t, []string{"acme", "acme", "acme"}, fake.tenants)
	assert.Equal(t, []string{"golden", "anchor", ""}, fake.names)
}

// TestAttestationVerifierREST_InvalidInputNotDelegated shows the service's
// input checks run before the hand-off on REST: a malformed endorsement is
// a 400 and the injected verifier never sees it.
func TestAttestationVerifierREST_InvalidInputNotDelegated(t *testing.T) {
	for _, tc := range []struct {
		name string
		body any
	}{
		{"reference-signer-without-key", map[string]string{"kind": "reference-signer"}},
		{"public-key-not-pem", &service.PutEndorsementRequest{Kind: service.EndorsementReferenceSigner, PublicKeyPEM: []byte("not pem")}},
		{"unknown-kind", &service.PutEndorsementRequest{Kind: "nonsense", PublicKeyPEM: restSeamPublicKeyPEM(t)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &restSeamVerifier{}
			h := verifierRouter(t, service.NewAttestationService(nil, nil, service.WithAttestationVerifier(fake)))
			w := serveJSON(t, h, http.MethodPut, "/api/v1/attestation/endorsements/anchor", tc.body)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			fake.mu.Lock()
			defer fake.mu.Unlock()
			assert.Empty(t, fake.verbs, "invalid input must not reach the injected verifier")
		})
	}
}
