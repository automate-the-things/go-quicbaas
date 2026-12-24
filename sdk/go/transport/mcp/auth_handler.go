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
	"encoding/json"
	"strings"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// authHandler handles Auth-specific request/response transformations for MCP transport.
type authHandler struct {
	transport *Transport
}

// newAuthHandler creates a new Auth handler.
func newAuthHandler(t *Transport) *authHandler {
	return &authHandler{transport: t}
}

// transformResponse transforms MCP tool response to SDK auth types.
func (h *authHandler) transformResponse(method string, resp interface{}) (interface{}, error) {
	if decode, ok := authSessionTransforms[method]; ok {
		return decode(method, resp)
	}
	switch method {
	case "Login":
		return h.transformLoginResponse(resp)
	case "RefreshToken":
		return h.transformRefreshTokenResponse(resp)
	case "ValidateToken":
		return h.transformValidateTokenResponse(resp)
	case "IntrospectToken":
		return h.transformIntrospectTokenResponse(resp)
	case "BeginLogin":
		return h.transformBeginLoginResponse(resp)
	case "FinishLogin":
		return h.transformFinishLoginResponse(resp)
	default:
		// For other methods, return as-is
		return resp, nil
	}
}

// authSessionTools routes the Auth session verbs to the self-service
// quicbaas_iam_session_* tools, which act only on the authenticated caller's
// own sessions.
var authSessionTools = map[string]string{
	"GetSession":        "quicbaas_iam_session_get",
	"ListSessions":      "quicbaas_iam_session_list",
	"RevokeSession":     "quicbaas_iam_session_revoke",
	"RevokeAllSessions": "quicbaas_iam_session_revoke_all",
}

// authSessionTransform decodes one session tool result into its SDK type.
type authSessionTransform func(method string, resp interface{}) (interface{}, error)

// authSessionTransforms gives O(1) dispatch from session verb to decoder.
var authSessionTransforms = map[string]authSessionTransform{
	"GetSession":        decodeMCPAuthSession,
	"ListSessions":      decodeMCPAuthSessionList,
	"RevokeSession":     decodeMCPAuthSessionRevoke,
	"RevokeAllSessions": decodeMCPAuthSessionRevoke,
}

// reencodeAuthSessionResult turns the generic tool result back into JSON so
// it can be decoded into a typed session view.
func reencodeAuthSessionResult(method string, resp interface{}) ([]byte, error) {
	if resp == nil {
		return nil, errors.NewInternal("mcp.auth."+method, "empty tool result")
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, "mcp.auth."+method,
			"failed to re-encode tool result")
	}
	return raw, nil
}

// decodeMCPAuthSession decodes the hash-free session view the get tool
// returns into the SDK session.
func decodeMCPAuthSession(method string, resp interface{}) (interface{}, error) {
	raw, err := reencodeAuthSessionResult(method, resp)
	if err != nil {
		return nil, err
	}
	var view iam.SessionView
	if err := json.Unmarshal(raw, &view); err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, "mcp.auth."+method,
			"failed to decode session view")
	}
	if view.ID == "" {
		return nil, errors.NewInternal("mcp.auth."+method, "session id missing")
	}
	return service.NewAuthSession(&view), nil
}

// decodeMCPAuthSessionList decodes the list tool's {"sessions": [...]} result
// into the SDK session list.
func decodeMCPAuthSessionList(method string, resp interface{}) (interface{}, error) {
	raw, err := reencodeAuthSessionResult(method, resp)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Sessions *[]iam.SessionView `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, "mcp.auth."+method,
			"failed to decode session list")
	}
	// An absent or null list is a malformed reply, not an empty one.
	if envelope.Sessions == nil {
		return nil, errors.NewInternal("mcp.auth."+method, "session list missing")
	}
	views := *envelope.Sessions
	sessions := make([]service.AuthSession, 0, len(views))
	for i := range views {
		if views[i].ID == "" {
			return nil, errors.NewInternal("mcp.auth."+method, "session list missing")
		}
		sessions = append(sessions, *service.NewAuthSession(&views[i]))
	}
	return &service.AuthListSessionsResponse{Sessions: sessions}, nil
}

// decodeMCPAuthSessionRevoke discards the revoke tools' acknowledgement: the
// SDK revoke verbs return only an error, which the transport already carries.
func decodeMCPAuthSessionRevoke(string, interface{}) (interface{}, error) {
	return nil, nil
}

// extractStringField extracts a string field from a map, checking both PascalCase and snake_case keys.
// Returns the value and true if found and successfully asserted as a string, or empty string and false otherwise.
func extractStringField(m map[string]interface{}, pascalKey, snakeKey string) (string, bool) {
	if v, ok := m[pascalKey]; ok {
		s, ok := v.(string)
		return s, ok
	}
	if v, ok := m[snakeKey]; ok {
		s, ok := v.(string)
		return s, ok
	}
	return "", false
}

// extractTimeField extracts a time field from a map, checking both PascalCase and snake_case keys.
// Returns the time value and true if found and successfully parsed, or zero time and false otherwise.
func extractTimeField(m map[string]interface{}, pascalKey, snakeKey string) (time.Time, bool) {
	if v, ok := m[pascalKey]; ok {
		if f, ok := v.(float64); ok {
			return time.Unix(0, int64(f)), true
		}
	}
	if v, ok := m[snakeKey]; ok {
		if f, ok := v.(float64); ok {
			return time.Unix(0, int64(f)), true
		}
	}
	return time.Time{}, false
}

// transformLoginResponse converts MCP login response to service.ExtendedLoginResponse.
func (h *authHandler) transformLoginResponse(resp interface{}) (*service.ExtendedLoginResponse, error) {
	m, ok := resp.(map[string]interface{})
	if !ok {
		return nil, errors.NewInternal("mcp.authHandler", "invalid response type for login")
	}

	result := &service.ExtendedLoginResponse{}

	// Handle both PascalCase (from server JSON) and snake_case keys
	accessToken, found := extractStringField(m, "AccessToken", "access_token")
	if !found {
		return nil, errors.NewInternal("mcp.authHandler", "missing or invalid access_token in login response")
	}
	result.AccessToken = accessToken

	refreshToken, found := extractStringField(m, "RefreshToken", "refresh_token")
	if found {
		result.RefreshToken = refreshToken
	}

	expiresAt, found := extractTimeField(m, "ExpiresAt", "expires_at")
	if found {
		result.ExpiresAt = expiresAt
	}

	tokenType, found := extractStringField(m, "TokenType", "token_type")
	if found {
		result.TokenType = tokenType
	}

	// Default token type if not set
	if result.TokenType == "" {
		result.TokenType = "Bearer"
	}

	return result, nil
}

// transformRefreshTokenResponse converts MCP refresh token response to service.ExtendedRefreshTokenResponse.
func (h *authHandler) transformRefreshTokenResponse(resp interface{}) (*service.ExtendedRefreshTokenResponse, error) {
	m, ok := resp.(map[string]interface{})
	if !ok {
		return nil, errors.NewInternal("mcp.authHandler", "invalid response type for refresh token")
	}

	result := &service.ExtendedRefreshTokenResponse{}

	// Handle both PascalCase and snake_case keys
	accessToken, found := extractStringField(m, "AccessToken", "access_token")
	if !found {
		return nil, errors.NewInternal("mcp.authHandler", "missing or invalid access_token in refresh token response")
	}
	result.AccessToken = accessToken

	refreshToken, found := extractStringField(m, "RefreshToken", "refresh_token")
	if found {
		result.RefreshToken = refreshToken
	}

	expiresAt, found := extractTimeField(m, "ExpiresAt", "expires_at")
	if found {
		result.ExpiresAt = expiresAt
	}

	tokenType, found := extractStringField(m, "TokenType", "token_type")
	if found {
		result.TokenType = tokenType
	}

	if result.TokenType == "" {
		result.TokenType = "Bearer"
	}

	return result, nil
}

// transformValidateTokenResponse converts MCP validate token response to service.TokenClaims.
func (h *authHandler) transformValidateTokenResponse(resp interface{}) (*service.TokenClaims, error) {
	m, ok := resp.(map[string]interface{})
	if !ok {
		return nil, errors.NewInternal("mcp.authHandler", "invalid response type for validate token")
	}

	result := &service.TokenClaims{}

	userID, found := extractStringField(m, "UserID", "user_id")
	if found {
		result.UserID = userID
	}

	username, found := extractStringField(m, "Username", "username")
	if found {
		result.Username = username
	}

	if v, ok := m["Roles"]; ok {
		if roles, ok := v.([]interface{}); ok {
			for _, r := range roles {
				if s, ok := r.(string); ok {
					result.Roles = append(result.Roles, s)
				}
			}
		}
	} else if v, ok := m["roles"]; ok {
		if roles, ok := v.([]interface{}); ok {
			for _, r := range roles {
				if s, ok := r.(string); ok {
					result.Roles = append(result.Roles, s)
				}
			}
		}
	}

	tenantID, found := extractStringField(m, "TenantID", "tenant_id")
	if found {
		result.TenantID = tenantID
	}

	expiresAt, found := extractTimeField(m, "ExpiresAt", "expires_at")
	if found {
		result.ExpiresAt = expiresAt
	}

	issuer, found := extractStringField(m, "Issuer", "issuer")
	if found {
		result.Issuer = issuer
	}

	return result, nil
}

// transformIntrospectTokenResponse converts the MCP tool result map into
// service.TokenIntrospection. The server encodes that same struct, so a JSON
// round-trip restores it field for field, including the RFC 3339 times.
func (h *authHandler) transformIntrospectTokenResponse(resp interface{}) (*service.TokenIntrospection, error) {
	data, err := json.Marshal(resp)
	if err != nil {
		return nil, errors.NewInternal("mcp.authHandler", "failed to re-marshal IntrospectToken response")
	}
	var out service.TokenIntrospection
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, errors.NewInternal("mcp.authHandler", "failed to decode IntrospectToken response")
	}
	return &out, nil
}

// isMCPAuthService returns true if the service is an Auth service.
func isMCPAuthService(service string) bool {
	serviceName := service
	if idx := strings.LastIndex(service, "."); idx >= 0 {
		serviceName = service[idx+1:]
	}
	return serviceName == "Auth"
}

// transformBeginLoginResponse converts the MCP tool result map into the
// canonical go-qrdb transport.BeginLoginResponse. The MCP server returns the
// JSON-encoded response object; a JSON round-trip honours the qrdb json tags
// (e.g. base64 nonce).
func (h *authHandler) transformBeginLoginResponse(resp interface{}) (*qrdbtransport.BeginLoginResponse, error) {
	data, err := json.Marshal(resp)
	if err != nil {
		return nil, errors.NewInternal("mcp.authHandler", "failed to re-marshal BeginLogin response")
	}
	var out qrdbtransport.BeginLoginResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, errors.NewInternal("mcp.authHandler", "failed to decode BeginLogin response")
	}
	return &out, nil
}

// transformFinishLoginResponse converts the MCP tool result map into the
// canonical QuicBaaS login-finish response (qrdb ceremony fields plus the
// session's renewal credential, which arrive flattened in one JSON object).
func (h *authHandler) transformFinishLoginResponse(resp interface{}) (*sdktransport.FinishLoginResponse, error) {
	data, err := json.Marshal(resp)
	if err != nil {
		return nil, errors.NewInternal("mcp.authHandler", "failed to re-marshal FinishLogin response")
	}
	out := sdktransport.FinishLoginResponse{FinishLoginResponse: &qrdbtransport.FinishLoginResponse{}}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, errors.NewInternal("mcp.authHandler", "failed to decode FinishLogin response")
	}
	return &out, nil
}
