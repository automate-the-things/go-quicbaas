// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"encoding/json"
	stderrors "errors"
	"strings"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// =============================================================================
// CeremonyClient implementation against the quicbaas MCP server.
//
// The qrdb SDK transport.CeremonyClient interface defines the canonical
// initialization-ceremony wire contract. The quicbaas MCP server exposes the
// same surface under go-qrdb's qrdb_ceremony_* tool names (see
// pkg/api/mcp/tools_ceremony on the daemon side). This file makes
// *Transport implement qrdbtransport.CeremonyClient so consumers can talk to
// the quicbaas MCP listener with the same client type they use against
// go-qrdb.
// =============================================================================

// Compile-time interface assertion.
var _ qrdbtransport.CeremonyClient = (*Transport)(nil)

// callCeremony calls a qrdb_ceremony_* tool through callBarrier and reports
// an unserved tool as a missing ceremony service. On a node without a
// ceremony service no MCP surface serves the qrdb_ceremony_* tools: go-qrdb
// registers them only when it has a ceremony service, and quicbaas's MCP
// module leaves them out as native duplicates. The server's unknown-tool
// refusal for exactly this tool is therefore returned as go-qrdb's
// CapabilityUnsupportedError with CodeUnimplemented, the unsupported
// capability the gRPC transport reports. Any other error, including an auth
// refusal or a tool-level error, passes through unchanged.
func (t *Transport) callCeremony(ctx context.Context, name string, args map[string]interface{}) (interface{}, error) {
	raw, err := t.callBarrier(ctx, name, args)
	if err != nil && isUnknownToolError(err, name) {
		return nil, errors.Wrap(
			&qrdbtransport.CapabilityUnsupportedError{Message: "mcp: ceremony service is not configured"},
			errors.CodeUnimplemented, "mcp."+name, "ceremony service is not configured")
	}
	return raw, err
}

// isUnknownToolError reports whether err is the MCP server's refusal of a
// call to the tool name because it does not serve that tool (mcp-go answers
// with ErrInvalidParams and "tool '<name>' not found").
func isUnknownToolError(err error, name string) bool {
	return stderrors.Is(err, mcp.ErrInvalidParams) && strings.Contains(err.Error(), "tool '"+name+"' not found")
}

// CeremonyInitialize starts the initialization ceremony by calling the
// qrdb_ceremony_initialize MCP tool. The officer list and SANs travel as
// JSON-encoded strings, the shape go-qrdb's native qrdb_ceremony_initialize
// declares.
func (t *Transport) CeremonyInitialize(ctx context.Context, req *qrdbtransport.CeremonyInitializeRequest) (*qrdbtransport.CeremonyInitializeResponse, error) {
	if req == nil {
		return nil, errors.NewInvalidInput("mcp.CeremonyInitialize", "request is required")
	}
	// The SO PIN is the request's own SOPin, or the PIN bound by
	// qrdbsdk.WithSOPIN when the request carries none, as in go-qrdb.
	soPIN, err := qrdbtransport.ResolveSOPIN(ctx, "CeremonyInitialize", req.SOPin)
	if err != nil {
		return nil, err
	}
	args := map[string]interface{}{
		"threshold": req.Threshold,
	}
	if len(soPIN) > 0 {
		args["so_pin"] = secretArg(soPIN)
	}
	if len(req.UserPin) > 0 {
		args["user_pin"] = secretArg(req.UserPin)
	}
	if req.CredentialSealStrategy != "" {
		args["credential_seal_strategy"] = req.CredentialSealStrategy
	}
	if len(req.Officers) > 0 {
		type wireOfficer struct {
			Username string `json:"username"`
			CSRPEM   string `json:"csr_pem"`
		}
		officers := make([]wireOfficer, len(req.Officers))
		for i, o := range req.Officers {
			officers[i] = wireOfficer{Username: o.Username, CSRPEM: o.CSRPEM}
		}
		b, err := json.Marshal(officers)
		if err != nil {
			return nil, errors.Wrap(err, errors.CodeInvalidInput, "mcp.CeremonyInitialize", "failed to encode officers")
		}
		args["officers"] = string(b)
	}
	if req.Hostname != "" {
		args["hostname"] = req.Hostname
	}
	if len(req.SANs) > 0 {
		b, err := json.Marshal(req.SANs)
		if err != nil {
			return nil, errors.Wrap(err, errors.CodeInvalidInput, "mcp.CeremonyInitialize", "failed to encode sans")
		}
		args["sans"] = string(b)
	}

	raw, err := t.callCeremony(ctx, "qrdb_ceremony_initialize", args)
	if err != nil {
		return nil, err
	}
	var resp qrdbtransport.CeremonyInitializeResponse
	if err := remarshalBarrier(raw, &resp); err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, "mcp.CeremonyInitialize", "failed to decode response")
	}
	return &resp, nil
}

// CeremonyStatus returns the current ceremony state by calling the
// qrdb_ceremony_status MCP tool.
func (t *Transport) CeremonyStatus(ctx context.Context) (*qrdbtransport.CeremonyStatusResponse, error) {
	raw, err := t.callCeremony(ctx, "qrdb_ceremony_status", nil)
	if err != nil {
		return nil, err
	}
	var resp qrdbtransport.CeremonyStatusResponse
	if err := remarshalBarrier(raw, &resp); err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, "mcp.CeremonyStatus", "failed to decode response")
	}
	return &resp, nil
}

// CeremonySignCSR signs a CSR during the ceremony by calling the
// qrdb_ceremony_sign_csr MCP tool.
func (t *Transport) CeremonySignCSR(ctx context.Context, req *qrdbtransport.SignCSRInitRequest) (*qrdbtransport.SignCSRInitResponse, error) {
	if req == nil {
		return nil, errors.NewInvalidInput("mcp.CeremonySignCSR", "request is required")
	}
	// The SO PIN is the request's own SOPin, or the PIN bound by
	// qrdbsdk.WithSOPIN when the request carries none, as in go-qrdb.
	soPIN, err := qrdbtransport.ResolveSOPIN(ctx, "CeremonySignCSR", req.SOPin)
	if err != nil {
		return nil, err
	}
	args := map[string]interface{}{
		"username": req.Username,
		"csr_pem":  req.CSRPEM,
		"role":     req.Role,
	}
	if len(soPIN) > 0 {
		args["so_pin"] = secretArg(soPIN)
	}
	raw, err := t.callCeremony(ctx, "qrdb_ceremony_sign_csr", args)
	if err != nil {
		return nil, err
	}
	var resp qrdbtransport.SignCSRInitResponse
	if err := remarshalBarrier(raw, &resp); err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, "mcp.CeremonySignCSR", "failed to decode response")
	}
	return &resp, nil
}
