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
	"encoding/base64"
	"encoding/json"
	"testing"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMapToToolName_TrustedCA pins the #1330 MCP re-export of the go-xkms
// CAService: every method names the xkms_ca_* tool the server serves.
func TestMapToToolName_TrustedCA(t *testing.T) {
	tr := &Transport{}
	// The names the node's MCP server serves: the registry names of
	// pkg/api/mcp tools_xkms.go and tools_xkms_tcg.go with every dot an
	// underscore, and go-xkms's own xkms_ca_tcg_enroll.
	want := map[string]string{
		"GetCABundle":        "xkms_ca_getBundle",
		"GetCACertificate":   "xkms_ca_getCert",
		"SignCSR":            "xkms_ca_signCSR",
		"IssueCertificate":   "xkms_ca_issueCert",
		"RevokeCertificate":  "xkms_ca_revokeCert",
		"GenerateCRL":        "xkms_ca_generateCRL",
		"IsRevoked":          "xkms_ca_isRevoked",
		"IssueEKCertificate": "xkms_ca_tcg_issueEKCert",
		"IssueAKCertificate": "xkms_ca_tcg_issueAKCert",
		"SignTCGCSR":         "xkms_ca_tcg_signCSR",
		"EnrollDevice":       "xkms_ca_tcg_enroll",
	}
	for method, name := range want {
		if got := tr.mapToToolName(trustedCAServiceName, method); got != name {
			t.Errorf("mapToToolName(%q) = %q, want %q", method, got, name)
		}
	}
	// The 7 go-xkms CAService verbs and the 4 TCGCAService verbs (#1330).
	assert.Len(t, trustedCAMethodTools, 11)
	for _, method := range []string{"IssueEKCertificate", "IssueAKCertificate", "SignTCGCSR", "EnrollDevice"} {
		if got := tr.mapToToolName(tcgCAServiceName, method); got != want[method] {
			t.Errorf("mapToToolName(TCGCA, %q) = %q, want %q", method, got, want[method])
		}
	}
}

// knownArgs asserts every tool argument is one the server's xkms_ca_* tool
// reads.
func knownArgs(t *testing.T, args map[string]interface{}, names ...string) {
	t.Helper()
	allowed := map[string]bool{}
	for _, n := range names {
		allowed[n] = true
	}
	for k := range args {
		assert.True(t, allowed[k], "argument %q is not in the tool's InputSchema", k)
	}
}

// TestTCGCAEnrollDevice_OverMCP pins Security().TCGCA() on MCP: EnrollDevice
// calls go-xkms's xkms_ca_tcg_enroll with the request as JSON text in its one
// params_json argument, the packed CSR as base64, and decodes the go-xkms
// response (#1330).
func TestTCGCAEnrollDevice_OverMCP(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "xkms_ca_tcg_enroll",
		assertArgs: func(t *testing.T, args map[string]interface{}) {
			require.Len(t, args, 1, "params_json must be the only argument: %v", args)
			paramsJSON, ok := args["params_json"].(string)
			require.True(t, ok, "params_json = %T, want the request as JSON text", args["params_json"])
			var params map[string]interface{}
			require.NoError(t, json.Unmarshal([]byte(paramsJSON), &params))
			knownArgs(t, params, "common_name", "organization", "packed_csr", "tenant_id")
			assert.Equal(t, "dev-1", params["common_name"])
			assert.Equal(t, "Q1NS", params["packed_csr"])
		},
		result: map[string]interface{}{"iak_cert_der": "SUFL", "credential_blob": "QkxPQg=="},
	})
	defer cleanup()

	resp, err := tr.Request(context.Background(), tcgCAServiceName, "EnrollDevice",
		&xkmstransport.EnrollDeviceRequest{CommonName: "dev-1", PackedCSR: []byte("CSR")})
	require.NoError(t, err)
	out, ok := resp.(*xkmstransport.EnrollDeviceResponse)
	require.True(t, ok, "got %T", resp)
	assert.Equal(t, "IAK", string(out.IAKCertDER))
	assert.Equal(t, "BLOB", string(out.CredentialBlob))
}

// TestTrustedCASignCSR_OverMCP drives Security().TrustedCA().SignCSR's wire
// form end to end: the xkms_ca_signCSR tool takes the go-xkms request's fields
// as arguments (csr_pem as PEM text, attestation bytes as base64), and the tool's result decodes into
// go-xkms's SignCSRResponse.
func TestTrustedCASignCSR_OverMCP(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "xkms_ca_signCSR",
		assertArgs: func(t *testing.T, args map[string]interface{}) {
			knownArgs(t, args, "csr_pem", "profile", "validity_days", "tenant_id",
				"attestation_format", "attestation_chain", "attestation_data",
				"attestation_sig", "attestation_nonce")
			// csr_pem is the PEM text; the attestation bytes stay base64.
			assert.Equal(t, "-----BEGIN CERTIFICATE REQUEST-----", args["csr_pem"])
			assert.Equal(t, "server", args["profile"])
			assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("NONCE")), args["attestation_nonce"])
		},
		// The server's go-xkms response, JSON-encoded ([]byte as base64).
		result: map[string]interface{}{"certificate_pem": "TEVBRg==", "serial_number": "0a"},
	})
	defer cleanup()

	resp, err := tr.Request(context.Background(), trustedCAServiceName, "SignCSR",
		&xkmstransport.SignCSRRequest{
			CSRPEM: []byte("-----BEGIN CERTIFICATE REQUEST-----"), Profile: "server",
			AttestationNonce: []byte("NONCE"),
		})
	require.NoError(t, err)
	out, ok := resp.(*xkmstransport.SignCSRResponse)
	require.True(t, ok, "got %T", resp)
	assert.Equal(t, "LEAF", string(out.CertificatePEM))
	assert.Equal(t, "0a", out.SerialNumber)
}

// TestTrustedCAIsRevoked_OverMCP checks a second verb's arguments and result
// on the xkms_ca_isRevoked tool.
func TestTrustedCAIsRevoked_OverMCP(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "xkms_ca_isRevoked",
		assertArgs: func(t *testing.T, args map[string]interface{}) {
			knownArgs(t, args, "serial_number", "tenant_id")
			assert.Equal(t, "0a", args["serial_number"])
		},
		result: map[string]interface{}{"revoked": true},
	})
	defer cleanup()

	resp, err := tr.Request(context.Background(), trustedCAServiceName, "IsRevoked",
		&xkmstransport.IsRevokedRequest{SerialNumber: "0a"})
	require.NoError(t, err)
	out, ok := resp.(*xkmstransport.IsRevokedResponse)
	require.True(t, ok, "got %T", resp)
	assert.True(t, out.Revoked)
}

// TestTrustedCAIsRevoked_EmptyResultIsInternal pins that a nil or JSON-null
// tool result is an internal error, never a successful Revoked=false reply
// that would let a revoked certificate pass a check.
func TestTrustedCAIsRevoked_EmptyResultIsInternal(t *testing.T) {
	for name, result := range map[string]interface{}{
		"nil":      nil,
		"raw-null": json.RawMessage("null"),
		"nil-map":  map[string]interface{}(nil),
	} {
		t.Run(name, func(t *testing.T) {
			out, err := trustedCATransformResponse("IsRevoked", result)
			require.Error(t, err)
			assert.Nil(t, out)
			assert.Equal(t, sdkerrors.CodeInternal, sdkerrors.Code(err))
		})
	}

	out, err := trustedCATransformResponse("IsRevoked", map[string]interface{}{"revoked": false})
	require.NoError(t, err, "an explicit verdict still decodes")
	assert.False(t, out.(*xkmstransport.IsRevokedResponse).Revoked)
}

// TestTrustedCATransformRequest_RejectsBadInput keeps the typed contract.
func TestTrustedCATransformRequest_RejectsBadInput(t *testing.T) {
	_, err := trustedCATransformRequest("SignCSR", nil)
	require.Error(t, err)
	_, err = trustedCATransformRequest("SignCSR", &xkmstransport.IsRevokedRequest{})
	require.Error(t, err)
	_, err = trustedCATransformRequest("NoSuchMethod", &xkmstransport.IsRevokedRequest{})
	require.Error(t, err)
	_, err = trustedCATransformResponse("NoSuchMethod", nil)
	require.Error(t, err)
}
