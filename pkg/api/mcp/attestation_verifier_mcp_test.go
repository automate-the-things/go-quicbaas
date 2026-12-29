//go:build mcp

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

package mcp

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func TestAttestationVerifierTools_EndToEnd(t *testing.T) {
	store := attestationtest.NewMemoryStore()
	reg := newAttestationRegistry(t, service.NewAttestationService(nil, nil, service.WithAttestationStore(store)))
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	exec := func(tool string, args map[string]interface{}) map[string]interface{} {
		t.Helper()
		out, err := reg.executeAttestationTool(ctx, tool, args)
		require.NoError(t, err, tool)
		return out.(map[string]interface{})
	}

	akCA, err := attestationtest.NewAuthority("AK CA")
	require.NoError(t, err)
	signer, err := attestationtest.NewAuthority("pinned signer")
	require.NoError(t, err)
	pub, err := signer.PublicKeyPEM()
	require.NoError(t, err)
	ak, err := attestationtest.IssueAttestationKey(akCA, true)
	require.NoError(t, err)
	pcrs := attestationtest.PCRValues(0, 7)
	corim, err := attestationtest.SignCoRIM(pcrs, signer.Key, []*x509.Certificate(nil))
	require.NoError(t, err)

	e := exec("quicbaas_attestation_put_endorsement", map[string]interface{}{"name": "ak-ca", "kind": "ak-root", "certificate_pem": string(akCA.CertificatePEM())})
	assert.Equal(t, "ak-root", e["kind"])
	exec("quicbaas_attestation_put_endorsement", map[string]interface{}{"name": "signer", "kind": "reference-signer", "public_key_pem": string(pub)})
	listed := exec("quicbaas_attestation_list_endorsements", map[string]interface{}{})
	assert.Len(t, listed["endorsements"], 2)

	rv := exec("quicbaas_attestation_put_reference_values", map[string]interface{}{"name": "golden", "signed_corim": base64.StdEncoding.EncodeToString(corim)})
	assert.Equal(t, []uint32{0, 7}, rv["pcr_indices"])
	got := exec("quicbaas_attestation_get_reference_values", map[string]interface{}{"name": "golden"})
	assert.Equal(t, base64.StdEncoding.EncodeToString(corim), got["signed_corim"])
	all := exec("quicbaas_attestation_list_reference_values", nil)
	assert.Len(t, all["reference_values"], 1)

	quote, err := attestationtest.SignQuote(ak, pcrs, []byte("n"))
	require.NoError(t, err)
	pcrArg := map[string]interface{}{}
	for idx, v := range pcrs {
		pcrArg[intToDecimal(idx)] = base64.StdEncoding.EncodeToString(v)
	}
	result := exec("quicbaas_attestation_appraise_quote", map[string]interface{}{
		"ak_certificate_pem": string(ak.CertificatePEM()),
		"quote":              base64.StdEncoding.EncodeToString(quote.Attest),
		"signature":          base64.StdEncoding.EncodeToString(quote.Signature),
		"nonce":              base64.StdEncoding.EncodeToString([]byte("n")),
		"pcrs":               pcrArg,
		"reference_values":   "golden",
	})
	assert.Equal(t, true, result["verified"], "%+v", result)
	assert.Equal(t, "signed", result["baseline_source"])

	assert.Equal(t, true, exec("quicbaas_attestation_delete_reference_values", map[string]interface{}{"name": "golden"})["deleted"])
	assert.Equal(t, true, exec("quicbaas_attestation_delete_endorsement", map[string]interface{}{"name": "signer"})["deleted"])
}

// mcpAppraiseVerifier is an injected service.AttestationVerifier that keeps
// the AppraiseQuote request it was given.
type mcpAppraiseVerifier struct {
	mu        sync.Mutex
	calls     int
	appraised *service.AppraiseQuoteRequest
}

var _ service.AttestationVerifier = (*mcpAppraiseVerifier)(nil)

func (f *mcpAppraiseVerifier) PutEndorsement(context.Context, *service.PutEndorsementRequest) (*service.Endorsement, error) {
	return nil, errors.New("unused")
}

func (f *mcpAppraiseVerifier) ListEndorsements(context.Context, *service.ListEndorsementsRequest) (*service.ListEndorsementsResponse, error) {
	return nil, errors.New("unused")
}

func (f *mcpAppraiseVerifier) DeleteEndorsement(context.Context, *service.DeleteEndorsementRequest) error {
	return errors.New("unused")
}

func (f *mcpAppraiseVerifier) PutReferenceValues(context.Context, *service.PutReferenceValuesRequest) (*service.ReferenceValues, error) {
	return nil, errors.New("unused")
}

func (f *mcpAppraiseVerifier) GetReferenceValues(context.Context, *service.GetReferenceValuesRequest) (*service.ReferenceValues, error) {
	return nil, errors.New("unused")
}

func (f *mcpAppraiseVerifier) ListReferenceValues(context.Context) (*service.ListReferenceValuesResponse, error) {
	return nil, errors.New("unused")
}

func (f *mcpAppraiseVerifier) DeleteReferenceValues(context.Context, *service.DeleteReferenceValuesRequest) error {
	return errors.New("unused")
}

func (f *mcpAppraiseVerifier) AppraiseQuote(_ context.Context, req *service.AppraiseQuoteRequest) (*service.AttestationResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.appraised = req
	return &service.AttestationResult{Verified: true, ReferenceValues: req.ReferenceValues}, nil
}

// TestAttestationVerifierTools_AppraiseQuoteLaunchLog proves the tool hands
// pcr_bank and every field of launch_log to the verifier, that an empty log
// arrives as nil, and that a malformed log never reaches it.
func TestAttestationVerifierTools_AppraiseQuoteLaunchLog(t *testing.T) {
	fake := &mcpAppraiseVerifier{}
	reg := newAttestationRegistry(t, service.NewAttestationService(nil, nil, service.WithAttestationVerifier(fake)))
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	at := time.Date(2026, 12, 23, 10, 11, 12, 345, time.UTC)
	b64 := base64.StdEncoding.EncodeToString

	_, err := reg.executeAttestationTool(ctx, "quicbaas_attestation_appraise_quote", map[string]interface{}{
		"ak_certificate_pem": "x", "reference_values": "golden", "pcr_bank": "sha256",
		"launch_log": []interface{}{
			map[string]interface{}{"sequence": float64(1), "kind": "anchor", "base": b64([]byte("base-1")), "pcr": float64(23), "bank": "sha256", "measurement": b64([]byte("m-1")), "chain": "chain-1"},
			map[string]interface{}{
				"sequence": float64(2), "kind": "launch", "base": b64([]byte("base-2")), "image": "img", "image_digest": "sha256:img",
				"config_digest": "sha256:cfg", "policy_digest": "sha256:pol", "trust_label": "trusted", "allow_unsigned": "no",
				"pcr": float64(16), "bank": "sha384", "measurement": b64([]byte("m-2")), "recorded_at": at.Format(time.RFC3339Nano), "chain": "chain-2",
			},
		},
	})
	require.NoError(t, err)
	fake.mu.Lock()
	got := fake.appraised
	fake.mu.Unlock()
	require.NotNil(t, got)
	assert.Equal(t, "sha256", got.PCRBank)
	assert.Equal(t, []orchestration.MeasurementLogEntry{
		{Sequence: 1, Kind: "anchor", Base: []byte("base-1"), PCR: 23, Bank: "sha256", Measurement: []byte("m-1"), Chain: "chain-1"},
		{
			Sequence: 2, Kind: "launch", Base: []byte("base-2"), Image: "img", ImageDigest: "sha256:img",
			ConfigDigest: "sha256:cfg", PolicyDigest: "sha256:pol", TrustLabel: "trusted", AllowUnsigned: "no",
			PCR: 16, Bank: "sha384", Measurement: []byte("m-2"), RecordedAt: at, Chain: "chain-2",
		},
	}, got.LaunchLog)

	for _, empty := range []interface{}{nil, []interface{}{}} {
		_, err = reg.executeAttestationTool(ctx, "quicbaas_attestation_appraise_quote", map[string]interface{}{
			"ak_certificate_pem": "x", "reference_values": "golden", "launch_log": empty,
		})
		require.NoError(t, err)
		fake.mu.Lock()
		got = fake.appraised
		fake.mu.Unlock()
		assert.Nil(t, got.LaunchLog, "%v", empty)
	}

	fake.mu.Lock()
	calls := fake.calls
	fake.mu.Unlock()
	for _, bad := range []interface{}{
		"not-an-array",
		[]interface{}{map[string]interface{}{"sequence": float64(1), "kind": "launch", "recorded_at": "yesterday"}},
	} {
		_, err = reg.executeAttestationTool(ctx, "quicbaas_attestation_appraise_quote", map[string]interface{}{
			"ak_certificate_pem": "x", "reference_values": "golden", "launch_log": bad,
		})
		assert.Error(t, err, "%v", bad)
	}
	fake.mu.Lock()
	assert.Equal(t, calls, fake.calls, "a malformed launch_log never reaches the verifier")
	fake.mu.Unlock()
}

func TestAttestationVerifierTools_Errors(t *testing.T) {
	store := attestationtest.NewMemoryStore()
	reg := newAttestationRegistry(t, service.NewAttestationService(nil, nil, service.WithAttestationStore(store)))
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	for tool, args := range map[string]map[string]interface{}{
		"quicbaas_attestation_put_endorsement":         {"name": "x", "kind": "nope"},
		"quicbaas_attestation_delete_endorsement":      {"name": "missing"},
		"quicbaas_attestation_put_reference_values":    {"name": "x", "signed_corim": "!!!"},
		"quicbaas_attestation_get_reference_values":    {"name": "missing"},
		"quicbaas_attestation_delete_reference_values": {"name": "missing"},
		"quicbaas_attestation_appraise_quote":          {"quote": "!!!"},
	} {
		_, err := reg.executeAttestationTool(ctx, tool, args)
		assert.Error(t, err, tool)
	}
	_, err := reg.executeAttestationTool(ctx, "quicbaas_attestation_put_reference_values", map[string]interface{}{"name": "x"})
	assert.Error(t, err, "missing signed_corim")
	_, err = reg.executeAttestationTool(ctx, "quicbaas_attestation_appraise_quote", map[string]interface{}{"pcrs": map[string]interface{}{"zero": "AA=="}})
	assert.Error(t, err, "bad PCR index")
	_, err = reg.executeAttestationTool(ctx, "quicbaas_attestation_appraise_quote", map[string]interface{}{"pcrs": map[string]interface{}{"0": "!!"}})
	assert.Error(t, err, "bad PCR digest")
	_, err = reg.executeAttestationTool(ctx, "quicbaas_attestation_appraise_quote", map[string]interface{}{"launch_log": "not-an-array"})
	assert.Error(t, err, "launch_log not an array")
	_, err = reg.executeAttestationTool(ctx, "quicbaas_attestation_appraise_quote", map[string]interface{}{
		"launch_log": []interface{}{map[string]interface{}{"sequence": 1, "kind": "launch", "recorded_at": "yesterday"}},
	})
	assert.Error(t, err, "bad launch_log recorded_at")

	store.Fail = errors.New("down")
	for _, tool := range []string{"quicbaas_attestation_list_endorsements", "quicbaas_attestation_list_reference_values"} {
		_, err := reg.executeAttestationTool(ctx, tool, map[string]interface{}{})
		assert.Error(t, err, tool)
	}
	assert.True(t, isAttestationTool("quicbaas_attestation_appraise_quote"))
	assert.False(t, isAttestationTool("quicbaas_attestation_nope"))
}
