//go:build mcp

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

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// =============================================================================
// Ceremony MCP tools — quicbaas_ceremony_* surface.
//
// Mirrors the REST handlers in pkg/api/rest/handlers_ceremony.go so the MCP
// transport exposes an identical ceremony-lifecycle contract:
//
//   qrdb_ceremony_initialize
//   qrdb_ceremony_status
//   qrdb_ceremony_sign_csr
//   quicbaas_ceremony_list_officers
//
// All tools delegate to a CeremonyServicer installed via
// ToolRegistry.SetCeremonyService. When the service is unwired, every tool
// returns CeremonyServiceUnavailableError so MCP clients see a typed
// "service unavailable" condition rather than a nil-pointer panic.
// =============================================================================

// errCeremonyServiceUnavailableQB is the canonical QBError returned when the
// ceremony surface is not wired. Returning a QBError with the ErrUnavailable
// code lets pkg/api/mcp/server.go's mapErrorToJSONRPCError classify the
// condition through its explicit-code branch (ServiceUnavailable) instead of
// the generic "Tool execution failed" default.
var errCeremonyServiceUnavailableQB = &qberrors.QBError{
	Code: qberrors.ErrUnavailable,
	Op:   "mcp.ceremony",
	Err:  &CeremonyServiceUnavailableError{},
}

// CeremonyServiceUnavailableError is returned by every ceremony tool when the
// CeremonyServicer has not been wired into the ToolRegistry. Mirrors the REST
// 503-on-nil-facade behaviour. It is always wrapped in
// errCeremonyServiceUnavailableQB before being returned so the MCP error
// mapper classifies it as ServiceUnavailable.
type CeremonyServiceUnavailableError struct{}

// Error implements the error interface. The message contains "unavailable" so
// that even when unwrapped from its QBError envelope the MCP mapper's
// message-pattern fallback still classifies it correctly.
func (e *CeremonyServiceUnavailableError) Error() string {
	return "ceremony service unavailable: not configured"
}

// CeremonyFieldRequiredError is returned when a required field is missing
// from the tool arguments.
type CeremonyFieldRequiredError struct {
	Field string
}

// Error implements the error interface.
func (e *CeremonyFieldRequiredError) Error() string {
	return "ceremony: " + e.Field + " is required"
}

// CeremonyFieldConflictError is returned when mutually exclusive fields are
// both supplied (cert_pem and pubkey_pem on the external-officer tool).
type CeremonyFieldConflictError struct {
	Reason string
}

// Error implements the error interface.
func (e *CeremonyFieldConflictError) Error() string {
	return "ceremony: " + e.Reason
}

// CeremonyFieldInvalidError is returned when a tool argument is present but
// malformed (share_bytes that is not standard base64 on the external-officer
// tool). It is classified as invalid input.
type CeremonyFieldInvalidError struct {
	Field  string
	Reason string
	Err    error
}

// Error implements the error interface.
func (e *CeremonyFieldInvalidError) Error() string {
	if e.Err != nil {
		return "ceremony: invalid " + e.Field + ": " + e.Reason + ": " + e.Err.Error()
	}
	return "ceremony: invalid " + e.Field + ": " + e.Reason
}

// Unwrap returns the underlying decode error, if any.
func (e *CeremonyFieldInvalidError) Unwrap() error {
	return e.Err
}

// ErrorCode classifies the error as invalid input.
func (e *CeremonyFieldInvalidError) ErrorCode() qberrors.ErrorCode {
	return qberrors.ErrInvalidInput
}

// registerCeremonyTools adds every quicbaas_ceremony_* tool definition to the
// registry. Dispatched via isCeremonyTool / executeCeremonyTool.
func (r *ToolRegistry) registerCeremonyTools() {
	r.addTool(ToolDefinition{
		Name:        "qrdb_ceremony_initialize",
		Description: "Initialise the system ceremony: issue the TLS certificate, optionally start M-of-N officer enrollment.",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"so_pin": map[string]interface{}{
					"type":        "string",
					"description": "Security Officer PIN.",
				},
				"user_pin": map[string]interface{}{
					"type":        "string",
					"description": "User PIN.",
				},
				"credential_seal_strategy": map[string]interface{}{
					"type":        "string",
					"description": "Optional credential-seal strategy override.",
				},
				"threshold": map[string]interface{}{
					"type":        "integer",
					"description": "M-of-N threshold; 0 selects single-admin mode.",
					"minimum":     0,
				},
				"officers": map[string]interface{}{
					"type":        "array",
					"description": "Officers participating in the ceremony.",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"username": map[string]interface{}{"type": "string"},
							"csr_pem":  map[string]interface{}{"type": "string"},
						},
					},
				},
				"hostname": map[string]interface{}{
					"type":        "string",
					"description": "Optional hostname for the issued TLS certificate.",
				},
				"sans": map[string]interface{}{
					"type":        "array",
					"description": "Optional Subject Alternative Names for the TLS certificate.",
					"items":       map[string]interface{}{"type": "string"},
				},
			},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "qrdb_ceremony_status",
		Description: "Return the current ceremony state and SPKI pin (when CA has been issued).",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "qrdb_ceremony_sign_csr",
		Description: "Sign a certificate-signing request during the initialisation ceremony.",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"username": map[string]interface{}{"type": "string", "description": "Officer or service username requesting CSR signing."},
				"so_pin":   map[string]interface{}{"type": "string", "description": "Security Officer PIN authorising the signing operation."},
				"csr_pem":  map[string]interface{}{"type": "string", "description": "PEM-encoded certificate-signing request."},
				"role":     map[string]interface{}{"type": "string", "description": "Certificate role profile to apply (e.g., security-officer, node)."},
			},
			"required": []string{"username", "csr_pem"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "quicbaas_ceremony_list_officers",
		Description: "Return the persistent ceremony-officer registry. The roster may be empty before any officers are enrolled.",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
	})

}

// ceremonyToolNames enumerates every tool name owned by the ceremony surface.
var ceremonyToolNames = map[string]struct{}{
	"qrdb_ceremony_initialize":        {},
	"qrdb_ceremony_status":            {},
	"qrdb_ceremony_sign_csr":          {},
	"quicbaas_ceremony_list_officers": {},
}

// isCeremonyTool reports whether the given tool name belongs to the ceremony
// surface.
func isCeremonyTool(name string) bool {
	_, ok := ceremonyToolNames[name]
	return ok
}

// ceremonyExecutor is the signature each per-tool handler implements.
type ceremonyExecutor func(context.Context, service.CeremonyServicer, map[string]interface{}) (interface{}, error)

// ceremonyExecutors is the map-based dispatch table for ceremony tools.
var ceremonyExecutors = map[string]ceremonyExecutor{
	"qrdb_ceremony_initialize":        executeCeremonyInitialize,
	"qrdb_ceremony_status":            executeCeremonyStatus,
	"qrdb_ceremony_sign_csr":          executeCeremonySignCSR,
	"quicbaas_ceremony_list_officers": executeCeremonyListOfficers,
}

// executeCeremonyTool dispatches a ceremony-surface call to the appropriate
// executor. Returns CeremonyServiceUnavailableError when the registry has no
// CeremonyServicer wired.
func (r *ToolRegistry) executeCeremonyTool(ctx context.Context, name string, args map[string]interface{}) (interface{}, error) {
	svc := r.ceremonySvc
	if svc == nil {
		return nil, errCeremonyServiceUnavailableQB
	}
	executor, ok := ceremonyExecutors[name]
	if !ok {
		return nil, errCeremonyServiceUnavailableQB
	}
	return executor(ctx, svc, args)
}

// ---------------------------------------------------------------------------
// Per-tool executors
// ---------------------------------------------------------------------------

// executeCeremonyInitialize implements qrdb_ceremony_initialize.
func executeCeremonyInitialize(ctx context.Context, svc service.CeremonyServicer, args map[string]interface{}) (interface{}, error) {
	req := &service.CeremonyInitRequest{
		SOPin:                  getString(args, "so_pin"),
		UserPin:                getString(args, "user_pin"),
		CredentialSealStrategy: getString(args, "credential_seal_strategy"),
		Threshold:              getInt(args, "threshold"),
		Hostname:               getString(args, "hostname"),
		SANs:                   parseCeremonySANs(args),
		Officers:               parseCeremonyOfficers(args),
	}
	info, err := svc.CeremonyInitialize(ctx, req)
	if err != nil {
		return nil, err
	}
	return ceremonyInitToMap(info), nil
}

// executeCeremonyStatus implements qrdb_ceremony_status.
func executeCeremonyStatus(ctx context.Context, svc service.CeremonyServicer, _ map[string]interface{}) (interface{}, error) {
	info, err := svc.CeremonyStatus(ctx)
	if err != nil {
		return nil, err
	}
	return ceremonyStatusToMap(info), nil
}

// executeCeremonySignCSR implements qrdb_ceremony_sign_csr.
func executeCeremonySignCSR(ctx context.Context, svc service.CeremonyServicer, args map[string]interface{}) (interface{}, error) {
	username := getString(args, "username")
	if username == "" {
		return nil, &CeremonyFieldRequiredError{Field: "username"}
	}
	csrPEM := getString(args, "csr_pem")
	if csrPEM == "" {
		return nil, &CeremonyFieldRequiredError{Field: "csr_pem"}
	}
	soPin := getString(args, "so_pin")
	role := getString(args, "role")
	result, err := svc.CeremonySignCSR(ctx, username, soPin, csrPEM, role)
	if err != nil {
		return nil, err
	}
	return ceremonySignCSRToMap(result), nil
}

// executeCeremonyListOfficers implements quicbaas_ceremony_list_officers.
// The CeremonyServicer facade does not (yet) expose a typed ListOfficers
// method; the REST handler returns an empty roster in this case so the UI's
// list component renders an empty-state rather than a banner error. The MCP
// tool mirrors that exact shape.
func executeCeremonyListOfficers(_ context.Context, _ service.CeremonyServicer, _ map[string]interface{}) (interface{}, error) {
	return map[string]interface{}{
		"officers": []interface{}{},
	}, nil
}

// ---------------------------------------------------------------------------
// Helpers — argument parsing and response mapping
// ---------------------------------------------------------------------------

// parseCeremonySANs reads the "sans" argument as a JSON array of strings or
// as a string holding one, the shape go-qrdb's native tool declares.
func parseCeremonySANs(args map[string]interface{}) []string {
	if sans := getStringSlice(args, "sans"); sans != nil {
		return sans
	}
	raw := getString(args, "sans")
	if raw == "" {
		return nil
	}
	var sans []string
	if err := json.Unmarshal([]byte(raw), &sans); err != nil {
		return nil
	}
	return sans
}

// parseCeremonyOfficers extracts a list of CeremonyOfficer from the args
// "officers" key: a JSON array of objects with username + csr_pem fields, or
// a string holding that array (go-qrdb's native shape). Missing/empty entries
// are skipped.
func parseCeremonyOfficers(args map[string]interface{}) []service.CeremonyOfficer {
	raw, ok := args["officers"]
	if !ok || raw == nil {
		return nil
	}
	if s, isString := raw.(string); isString {
		var decoded []interface{}
		if err := json.Unmarshal([]byte(s), &decoded); err != nil {
			return nil
		}
		raw = decoded
	}
	list, ok := raw.([]interface{})
	if !ok {
		return nil
	}
	out := make([]service.CeremonyOfficer, 0, len(list))
	for _, item := range list {
		entry, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		username := getString(entry, "username")
		if username == "" {
			continue
		}
		out = append(out, service.CeremonyOfficer{
			Username: username,
			CSRPEM:   getString(entry, "csr_pem"),
		})
	}
	return out
}

// ceremonyInitToMap renders a CeremonyInitInfo as the JSON wire shape shared
// with handlers_ceremony.go.
func ceremonyInitToMap(info *service.CeremonyInitInfo) map[string]interface{} {
	resp := map[string]interface{}{
		"spki_pin":     info.SPKIPin,
		"ca_cert_pem":  string(info.CACertPEM),
		"tls_cert_pem": string(info.TLSCertPEM),
		"state":        info.State,
		"share_count":  info.ShareCount,
	}
	// The SO identity is CSR-based; the server never holds officer private keys.
	return resp
}

// ceremonyStatusToMap renders a CeremonyStatusInfo as the JSON wire shape
// shared with handlers_ceremony.go.
func ceremonyStatusToMap(info *service.CeremonyStatusInfo) map[string]interface{} {
	resp := map[string]interface{}{
		"state": info.State,
	}
	if info.SPKIPin != "" {
		resp["spki_pin"] = info.SPKIPin
	}
	return resp
}

// ceremonySignCSRToMap renders a CeremonySignCSRResult as the JSON wire shape
// shared with handlers_ceremony.go.
func ceremonySignCSRToMap(r *service.CeremonySignCSRResult) map[string]interface{} {
	return map[string]interface{}{
		"cert_pem": string(r.CertPEM),
	}
}
