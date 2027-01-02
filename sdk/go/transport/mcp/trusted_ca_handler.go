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

// The re-exported go-xkms CAService (Security().TrustedCA()) over the MCP
// transport: each method maps onto the server's xkms_ca_* tool, which serves
// the same go-xkms CA as the REST /api/v1/xkms/ca/* routes (#1330).

package mcp

import (
	"encoding/json"
	"strings"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// trustedCAServiceName is the transport service name of the re-exported
// go-xkms CAService.
const trustedCAServiceName = "quicbaas.TrustedCA"

// isMCPTrustedCAService reports whether the service name targets the
// re-exported go-xkms CA.
func isMCPTrustedCAService(service string) bool {
	return strings.HasPrefix(service, trustedCAServiceName) || service == "TrustedCA" ||
		service == tcgCAServiceName || service == "TCGCA"
}

// tcgCAServiceName is the transport service name of the re-exported go-xkms
// TCGCAService (Security().TCGCA()). Its verbs are the xkms_ca_tcg_* tools
// and share this handler's tables: no TCG method name is a CA method name
// (#1330).
const tcgCAServiceName = "quicbaas.TCGCA"

// trustedCAMethodTools maps go-xkms CAService methods to the tool names the
// node serves. The node's MCP server registers each module tool under
// mcptool.ToolName of its registry name, which turns every dot of
// xkms.ca.* into an underscore, so the dotted names are not served.
var trustedCAMethodTools = map[string]string{
	"GetCABundle":       "xkms_ca_getBundle",
	"GetCACertificate":  "xkms_ca_getCert",
	"SignCSR":           "xkms_ca_signCSR",
	"IssueCertificate":  "xkms_ca_issueCert",
	"RevokeCertificate": "xkms_ca_revokeCert",
	"GenerateCRL":       "xkms_ca_generateCRL",
	"IsRevoked":         "xkms_ca_isRevoked",
	// go-xkms TCGCAService.
	"IssueEKCertificate": "xkms_ca_tcg_issueEKCert",
	"IssueAKCertificate": "xkms_ca_tcg_issueAKCert",
	"SignTCGCSR":         "xkms_ca_tcg_signCSR",
	"EnrollDevice":       "xkms_ca_tcg_enroll",
}

// trustedCAToolName returns the MCP tool name for a CAService method and
// whether the method is wired over MCP.
func trustedCAToolName(method string) (string, bool) {
	name, ok := trustedCAMethodTools[method]
	return name, ok
}

// trustedCARequestTypes checks each method's go-xkms request type.
var trustedCARequestTypes = map[string]func(interface{}) bool{
	"GetCABundle":       func(r interface{}) bool { v, ok := r.(*xkmstransport.GetCABundleRequest); return ok && v != nil },
	"GetCACertificate":  func(r interface{}) bool { v, ok := r.(*xkmstransport.GetCACertificateRequest); return ok && v != nil },
	"SignCSR":           func(r interface{}) bool { v, ok := r.(*xkmstransport.SignCSRRequest); return ok && v != nil },
	"IssueCertificate":  func(r interface{}) bool { v, ok := r.(*xkmstransport.IssueCertificateRequest); return ok && v != nil },
	"RevokeCertificate": func(r interface{}) bool { v, ok := r.(*xkmstransport.RevokeCertificateRequest); return ok && v != nil },
	"GenerateCRL":       func(r interface{}) bool { v, ok := r.(*xkmstransport.GenerateCRLRequest); return ok && v != nil },
	"IsRevoked":         func(r interface{}) bool { v, ok := r.(*xkmstransport.IsRevokedRequest); return ok && v != nil },
	"IssueEKCertificate": func(r interface{}) bool {
		v, ok := r.(*xkmstransport.IssueEKCertificateRequest)
		return ok && v != nil
	},
	"IssueAKCertificate": func(r interface{}) bool {
		v, ok := r.(*xkmstransport.IssueAKCertificateRequest)
		return ok && v != nil
	},
	"SignTCGCSR":   func(r interface{}) bool { v, ok := r.(*xkmstransport.SignTCGCSRRequest); return ok && v != nil },
	"EnrollDevice": func(r interface{}) bool { v, ok := r.(*xkmstransport.EnrollDeviceRequest); return ok && v != nil },
}

// trustedCATransformRequest converts a go-xkms CA request into the xkms_ca_*
// tool arguments the tools' InputSchemas declare.
func trustedCATransformRequest(method string, req interface{}) (map[string]interface{}, error) {
	op := "mcp.trustedca." + method
	check, ok := trustedCARequestTypes[method]
	if !ok {
		return nil, errors.NewUnimplemented(op, "method not exposed by the CA MCP tool set")
	}
	if !check(req) {
		return nil, errors.NewInvalidInput(op, "invalid request type, expected the go-xkms "+method+" request")
	}
	// The xkms_ca_* tools take the go-xkms request's fields as top-level
	// arguments under the same JSON names (byte fields as base64), except
	// csr_pem, which the signCSR tool takes as the PEM text itself.
	data, err := json.Marshal(req)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, op, "failed to encode request")
	}
	args := map[string]interface{}{}
	if err := json.Unmarshal(data, &args); err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, op, "failed to encode request")
	}
	if r, ok := req.(*xkmstransport.SignCSRRequest); ok {
		args["csr_pem"] = string(r.CSRPEM)
	}
	return args, nil
}

// trustedCAResponseTypes builds each method's go-xkms response value.
var trustedCAResponseTypes = map[string]func() interface{}{
	"GetCABundle":        func() interface{} { return &xkmstransport.GetCABundleResponse{} },
	"GetCACertificate":   func() interface{} { return &xkmstransport.GetCACertificateResponse{} },
	"SignCSR":            func() interface{} { return &xkmstransport.SignCSRResponse{} },
	"IssueCertificate":   func() interface{} { return &xkmstransport.IssueCertificateResponse{} },
	"RevokeCertificate":  func() interface{} { return &xkmstransport.RevokeCertificateResponse{} },
	"GenerateCRL":        func() interface{} { return &xkmstransport.GenerateCRLResponse{} },
	"IsRevoked":          func() interface{} { return &xkmstransport.IsRevokedResponse{} },
	"IssueEKCertificate": func() interface{} { return &xkmstransport.IssueEKCertificateResponse{} },
	"IssueAKCertificate": func() interface{} { return &xkmstransport.IssueAKCertificateResponse{} },
	"SignTCGCSR":         func() interface{} { return &xkmstransport.SignTCGCSRResponse{} },
	"EnrollDevice":       func() interface{} { return &xkmstransport.EnrollDeviceResponse{} },
}

// trustedCATransformResponse decodes an xkms_ca_* tool result (the server's
// go-xkms response, JSON-encoded) into the go-xkms response type.
func trustedCATransformResponse(method string, result interface{}) (interface{}, error) {
	op := "mcp.trustedca." + method
	mk, ok := trustedCAResponseTypes[method]
	if !ok {
		return nil, errors.NewUnimplemented(op, "method not exposed by the CA MCP tool set")
	}
	out := mk()
	// Every CA/TCG response carries data (IsRevoked's verdict, a certificate,
	// a CRL...): an empty or null tool result must not read as a successful
	// zero-value reply such as Revoked=false.
	if result == nil {
		return nil, errors.New(errors.CodeInternal, op, "empty tool result")
	}
	data, err := json.Marshal(result)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, op, "failed to re-encode tool result")
	}
	if s := strings.TrimSpace(string(data)); s == "" || s == "null" {
		return nil, errors.New(errors.CodeInternal, op, "empty tool result")
	}
	if method == "IsRevoked" {
		var reply isRevokedReply
		if err := json.Unmarshal(data, &reply); err != nil {
			return nil, errors.Wrap(err, errors.CodeInternal, op, "failed to decode tool result")
		}
		resp, err := reply.response(op)
		if err != nil {
			return nil, err
		}
		return resp, nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, op, "failed to decode tool result")
	}
	return out, nil
}

// isRevokedReply decodes an IsRevoked reply and tells an explicit
// revoked=false from a reply with no verdict, which must not read as "not
// revoked".
type isRevokedReply struct {
	xkmstransport.IsRevokedResponse
	Verdict *bool `json:"revoked"`
}

// response returns the reply, or an error when it carries no verdict.
func (r *isRevokedReply) response(op string) (*xkmstransport.IsRevokedResponse, error) {
	if r.Verdict == nil {
		return nil, errors.New(errors.CodeInternal, op, "response has no revoked field")
	}
	out := r.IsRevokedResponse
	out.Revoked = *r.Verdict
	return &out, nil
}
