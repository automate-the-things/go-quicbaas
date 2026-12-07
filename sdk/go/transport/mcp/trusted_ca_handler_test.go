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
// CAService: every method names the go-xkms module's canonical xkms_ca_* tool.
func TestMapToToolName_TrustedCA(t *testing.T) {
	tr := &Transport{}
	// The go-xkms module's tool names: mcptool.ToolName of each xkms.ca.*
	// method, which the composed node mounts.
	want := map[string]string{
		"GetCABundle":        "xkms_ca_bundle",
		"GetCACertificate":   "xkms_ca_certificate",
		"SignCSR":            "xkms_ca_sign-csr",
		"IssueCertificate":   "xkms_ca_issue",
		"RevokeCertificate":  "xkms_ca_revoke",
		"GenerateCRL":        "xkms_ca_crl",
		"IsRevoked":          "xkms_ca_is-revoked",
		"IssueEKCertificate": "xkms_ca_tcg_issue-ek",
		"IssueAKCertificate": "xkms_ca_tcg_issue-ak",
		"SignTCGCSR":         "xkms_ca_tcg_sign-csr",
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

// paramsJSON asserts the tool arguments are the go-xkms module's contract,
// exactly one string argument params_json, and returns it decoded.
func paramsJSON(t *testing.T, args map[string]interface{}) map[string]interface{} {
	t.Helper()
	require.Len(t, args, 1, "the module's tools take exactly one argument: %v", args)
	raw, ok := args["params_json"].(string)
	require.True(t, ok, "params_json must be a string: %v", args)
	var params map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(raw), &params))
	return params
}

// TestTCGCAEnrollDevice_OverMCP pins Security().TCGCA() on MCP: EnrollDevice
// calls xkms_ca_tcg_enroll with the request in params_json, the packed CSR as
// base64, and decodes the
// go-xkms response (#1330).
func TestTCGCAEnrollDevice_OverMCP(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "xkms_ca_tcg_enroll",
		assertArgs: func(t *testing.T, args map[string]interface{}) {
			args = paramsJSON(t, args)
			assert.Equal(t, "dev-1", args["common_name"])
			assert.Equal(t, "Q1NS", args["packed_csr"])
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
// form end to end: the xkms_ca_sign-csr tool takes the go-xkms request verbatim
// in params_json (csr_pem as base64), and the tool's result decodes into
// go-xkms's SignCSRResponse.
func TestTrustedCASignCSR_OverMCP(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "xkms_ca_sign-csr",
		assertArgs: func(t *testing.T, args map[string]interface{}) {
			args = paramsJSON(t, args)
			assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("-----BEGIN CERTIFICATE REQUEST-----")), args["csr_pem"])
			assert.Equal(t, "server", args["profile"])
		},
		// The server's go-xkms response, JSON-encoded ([]byte as base64).
		result: map[string]interface{}{"certificate_pem": "TEVBRg==", "serial_number": "0a"},
	})
	defer cleanup()

	resp, err := tr.Request(context.Background(), trustedCAServiceName, "SignCSR",
		&xkmstransport.SignCSRRequest{CSRPEM: []byte("-----BEGIN CERTIFICATE REQUEST-----"), Profile: "server"})
	require.NoError(t, err)
	out, ok := resp.(*xkmstransport.SignCSRResponse)
	require.True(t, ok, "got %T", resp)
	assert.Equal(t, "LEAF", string(out.CertificatePEM))
	assert.Equal(t, "0a", out.SerialNumber)
}

// TestTrustedCAIsRevoked_OverMCP checks a second verb's arguments and result
// on the xkms_ca_is-revoked tool.
func TestTrustedCAIsRevoked_OverMCP(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "xkms_ca_is-revoked",
		assertArgs: func(t *testing.T, args map[string]interface{}) {
			args = paramsJSON(t, args)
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
