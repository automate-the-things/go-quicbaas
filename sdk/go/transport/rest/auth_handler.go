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

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/bodysecret"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// Auth service prefix for routing.
const (
	authServicePrefix = "quicbaas.Auth"
)

// Session-verb routes. quicbaas serves these under its own /api/v1/iam/
// namespace; /api/v1/auth/ belongs to the composed xkms node and redeems
// against xkms's token store, not quicbaas's (go-quicbaas#259).
const (
	authLogoutPath   = "/api/v1/iam/logout"
	authRefreshPath  = "/api/v1/iam/refresh"
	authValidatePath = "/api/v1/iam/validate"
)

// authIntrospectPath is the RFC 7662 introspection endpoint. It takes a
// form-encoded body and authenticates the caller by mTLS or client
// credentials, not by a bearer token.
const authIntrospectPath = "/oauth2/introspect"

// isAuthService checks if the service name is an Auth service.
func isAuthService(svc string) bool {
	return strings.HasPrefix(svc, authServicePrefix)
}

// authRESTHandler handles Auth service requests over REST.
type authRESTHandler struct {
	transport *Transport
}

// newAuthRESTHandler creates a new Auth REST handler.
func newAuthRESTHandler(t *Transport) *authRESTHandler {
	return &authRESTHandler{transport: t}
}

// loginResponse represents the REST API login response.
type authLoginResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	ExpiresAt    string `json:"expires_at"`
}

// refreshTokenRequest is the internal request type for token refresh.
type authRefreshTokenRequest struct {
	RefreshToken string `json:"refresh_token"`
}

// validateTokenResponse represents the REST API validate token response.
type authValidateTokenResponse struct {
	Valid     bool     `json:"valid"`
	UserID    string   `json:"user_id"`
	Username  string   `json:"username"`
	TenantID  string   `json:"tenant_id"`
	Roles     []string `json:"roles"`
	ExpiresAt string   `json:"expires_at"`
	IsRevoked bool     `json:"is_revoked"`
}

// handleRequest routes Auth requests to the appropriate handler based on method name.
func (h *authRESTHandler) handleRequest(ctx context.Context, svc, method string, req interface{}) (interface{}, error) {
	switch method {
	case "Login":
		return h.handleLogin(ctx, req)
	case "Logout":
		return h.handleLogout(ctx, req)
	case "RefreshToken":
		return h.handleRefreshToken(ctx, req)
	case "ValidateToken":
		return h.handleValidateToken(ctx, req)
	case "IntrospectToken":
		return h.handleIntrospectToken(ctx, req)
	case "BeginLogin":
		return h.handleBeginLogin(ctx, req)
	case "FinishLogin":
		return h.handleFinishLogin(ctx, req)
	default:
		return nil, errors.NewUnimplemented("authRESTHandler.handleRequest",
			"unsupported method: "+method)
	}
}

// handleLogin is the retired legacy username/password login verb. The locked
// architecture has no passwords; authentication is cert/factor-based. This
// path previously submitted an empty password to the server, which is unsafe.
// It now fails closed with a typed PasswordLoginUnsupportedError directing the
// caller to the unified login ceremony (BeginLogin/FinishLogin) with an mtls,
// fido2, or piv factor. The method is retained so the router and downstream
// callers keep compiling; it never reaches the network.
func (h *authRESTHandler) handleLogin(_ context.Context, _ interface{}) (interface{}, error) {
	return nil, errors.NewPasswordLoginUnsupported("authRESTHandler.handleLogin")
}

// handleLogout handles Logout requests.
func (h *authRESTHandler) handleLogout(ctx context.Context, req interface{}) (interface{}, error) {
	accessToken, err := accessTokenFromRequest("authRESTHandler.handleLogout", req)
	if err != nil {
		return nil, err
	}

	// The route is session-authenticated: the server's middleware reads the
	// bearer from the Authorization header before the handler runs, so the
	// token travels there, not in the body.
	var resp map[string]interface{}
	err = h.transport.doJSONRequestWithHeaders(ctx, http.MethodPost, authLogoutPath, nil, &resp,
		bearerHeader(accessToken))
	if err != nil {
		return nil, err
	}

	// Return nil to indicate success (matches gRPC handler behavior)
	return nil, nil
}

// accessTokenFromRequest extracts the "access_token" field from a logout or
// validate request, which callers pass either as a map or as a struct.
func accessTokenFromRequest(op string, req interface{}) (string, error) {
	reqMap, ok := req.(map[string]interface{})
	if !ok {
		var err error
		reqMap, err = toMap(req)
		if err != nil {
			return "", errors.NewInvalidInput(op, "invalid request type")
		}
	}
	return getString(reqMap, "access_token"), nil
}

// bearerHeader returns the per-request Authorization header for token.
func bearerHeader(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

// handleRefreshToken handles RefreshToken requests.
func (h *authRESTHandler) handleRefreshToken(ctx context.Context, req interface{}) (interface{}, error) {
	var refreshToken string

	switch r := req.(type) {
	case map[string]interface{}:
		refreshToken = refreshTokenFromMap(r)
	default:
		reqMap, err := toMap(req)
		if err != nil {
			return nil, errors.NewInvalidInput("authRESTHandler.handleRefreshToken",
				"invalid request type")
		}
		refreshToken = refreshTokenFromMap(reqMap)
	}
	if refreshToken == "" {
		return nil, errors.NewInvalidInput("authRESTHandler.handleRefreshToken",
			"refresh token is required")
	}

	refreshReq := authRefreshTokenRequest{
		RefreshToken: refreshToken,
	}

	// The refresh token is in the body: the shared credential policy treats
	// the call as credentialed (#3153).
	ctx = bodysecret.With(ctx)

	// Make the HTTP request
	var resp authLoginResponse
	err := h.transport.doJSONRequest(ctx, http.MethodPost, authRefreshPath, refreshReq, &resp)
	if err != nil {
		return nil, err
	}

	// Parse expires_at timestamp
	expiresAt, err := time.Parse(time.RFC3339, resp.ExpiresAt)
	if err != nil {
		// Fallback: calculate from expires_in
		expiresAt = time.Now().Add(time.Duration(resp.ExpiresIn) * time.Second)
	}

	// Convert to SDK response type. The rotated refresh token MUST be carried
	// back: the server revokes the presented one, so a client that keeps the
	// old value is locked out at the next renewal.
	return &service.ExtendedRefreshTokenResponse{
		AccessToken:  resp.AccessToken,
		TokenType:    resp.TokenType,
		ExpiresAt:    expiresAt,
		RefreshToken: resp.RefreshToken,
	}, nil
}

// refreshTokenFromMap reads the refresh token from a decoded request map. The
// SDK marshals service.RefreshTokenRequest (Go field names, no json tags) while
// callers that hand-build a map use the wire name, so both spellings resolve.
func refreshTokenFromMap(m map[string]interface{}) string {
	if v := getString(m, "refresh_token"); v != "" {
		return v
	}
	return getString(m, "RefreshToken")
}

// handleValidateToken handles ValidateToken requests.
func (h *authRESTHandler) handleValidateToken(ctx context.Context, req interface{}) (interface{}, error) {
	accessToken, err := accessTokenFromRequest("authRESTHandler.handleValidateToken", req)
	if err != nil {
		return nil, err
	}

	// The bearer is a per-request header: the transport's shared headers
	// carry the caller's own credential and must not be touched. The server
	// answers 200 {"valid":false} for a rejected token, so Valid comes from
	// the body, not the status code.
	var resp authValidateTokenResponse
	err = h.transport.doJSONRequestWithHeaders(ctx, http.MethodPost, authValidatePath, nil, &resp,
		bearerHeader(accessToken))
	if err != nil {
		return nil, err
	}

	// Parse expires_at timestamp
	expiresAt, err := time.Parse(time.RFC3339, resp.ExpiresAt)
	if err != nil {
		expiresAt = time.Time{}
	}

	// Convert to SDK response type
	return &service.TokenClaims{
		Valid:     resp.Valid,
		UserID:    resp.UserID,
		Username:  resp.Username,
		TenantID:  resp.TenantID,
		Roles:     resp.Roles,
		ExpiresAt: expiresAt,
	}, nil
}

// authIntrospectResponse is the RFC 7662 introspection reply served at
// authIntrospectPath; times are Unix seconds.
type authIntrospectResponse struct {
	Active       bool     `json:"active"`
	Scope        string   `json:"scope"`
	ClientID     string   `json:"client_id"`
	Username     string   `json:"username"`
	TokenType    string   `json:"token_type"`
	ExpiresAt    int64    `json:"exp"`
	IssuedAt     int64    `json:"iat"`
	NotBefore    int64    `json:"nbf"`
	Subject      string   `json:"sub"`
	Audience     []string `json:"aud"`
	Issuer       string   `json:"iss"`
	JTI          string   `json:"jti"`
	AttestLevel  string   `json:"attest_level"`
	AttestAAGUID string   `json:"attest_aaguid"`
}

// handleIntrospectToken handles IntrospectToken requests. The server answers
// 200 {"active":false} for a token it does not accept, so an inactive reply
// carries nothing but Active=false.
func (h *authRESTHandler) handleIntrospectToken(ctx context.Context, req interface{}) (interface{}, error) {
	const op = "authRESTHandler.handleIntrospectToken"
	introspectReq, ok := req.(*service.IntrospectTokenRequest)
	if !ok || introspectReq == nil {
		return nil, errors.NewInvalidInput(op, "invalid request type, expected *service.IntrospectTokenRequest")
	}

	// The token under inspection is in the body (#3153).
	ctx = bodysecret.With(ctx)
	form := url.Values{"token": {introspectReq.Token}}
	raw, err := h.transport.doRawRequest(ctx, http.MethodPost, authIntrospectPath,
		[]byte(form.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if err != nil {
		return nil, err
	}

	var resp authIntrospectResponse
	if err := json.Unmarshal(raw.Body, &resp); err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, op, "failed to decode introspection response")
	}
	if !resp.Active {
		return &service.TokenIntrospection{Active: false}, nil
	}
	return &service.TokenIntrospection{
		Active:       true,
		Scope:        resp.Scope,
		ClientID:     resp.ClientID,
		Username:     resp.Username,
		TokenType:    resp.TokenType,
		ExpiresAt:    unixToTime(resp.ExpiresAt),
		IssuedAt:     unixToTime(resp.IssuedAt),
		NotBefore:    unixToTime(resp.NotBefore),
		Subject:      resp.Subject,
		Audience:     resp.Audience,
		Issuer:       resp.Issuer,
		JTI:          resp.JTI,
		AttestLevel:  resp.AttestLevel,
		AttestAAGUID: resp.AttestAAGUID,
	}, nil
}

// =============================================================================
// Unified Login Ceremony (REST client)
// =============================================================================

// restBeginLoginRequest is the JSON body for POST /api/v1/auth/login/begin.
type restBeginLoginRequest struct {
	Type     string `json:"type"`
	Hint     string `json:"hint,omitempty"`
	TenantID string `json:"tenant_id,omitempty"`
}

// restBeginLoginResponse mirrors transport.BeginLoginResponse over JSON.
type restBeginLoginResponse struct {
	SessionID         string            `json:"session_id"`
	Nonce             []byte            `json:"nonce"`
	ChallengeMetadata map[string]string `json:"challenge_metadata,omitempty"`
	ExpiresAt         string            `json:"expires_at"`
}

// restFinishLoginRequest is the JSON body for POST /api/v1/auth/login/finish.
type restFinishLoginRequest struct {
	SessionID      string            `json:"session_id"`
	Type           string            `json:"type"`
	LookupKey      []byte            `json:"lookup_key,omitempty"`
	AltLookupKeys  [][]byte          `json:"alt_lookup_keys,omitempty"`
	Signature      []byte            `json:"signature,omitempty"`
	MethodMetadata map[string]string `json:"method_metadata,omitempty"`
}

// restLoginIdentity mirrors transport.Identity over JSON.
type restLoginIdentity struct {
	Subject  string   `json:"subject"`
	TenantID string   `json:"tenant_id"`
	Roles    []string `json:"roles,omitempty"`
}

// restFinishLoginResponse mirrors the REST login-finish JSON body.
type restFinishLoginResponse struct {
	Bearer    string             `json:"bearer"`
	Identity  *restLoginIdentity `json:"identity,omitempty"`
	ExpiresAt string             `json:"expires_at"`
	FactorID  string             `json:"factor_id,omitempty"`
	// RefreshToken / RefreshExpiresAt carry the session's renewal credential.
	RefreshToken     string `json:"refresh_token,omitempty"`
	RefreshExpiresAt string `json:"refresh_expires_at,omitempty"`
}

// handleBeginLogin posts a BeginLogin request to the REST login-begin endpoint.
func (h *authRESTHandler) handleBeginLogin(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*qrdbtransport.BeginLoginRequest)
	if !ok {
		return nil, errors.NewInvalidInput("authRESTHandler.handleBeginLogin",
			"invalid request type, expected *transport.BeginLoginRequest")
	}
	body := restBeginLoginRequest{
		Type:     string(r.Type),
		Hint:     r.Hint,
		TenantID: r.TenantID,
	}
	var resp restBeginLoginResponse
	if err := h.transport.doJSONRequest(ctx, http.MethodPost, "/api/v1/auth/login/begin", body, &resp); err != nil {
		return nil, err
	}
	out := &qrdbtransport.BeginLoginResponse{
		SessionID:         resp.SessionID,
		Nonce:             resp.Nonce,
		ChallengeMetadata: resp.ChallengeMetadata,
	}
	if resp.ExpiresAt != "" {
		if parsed, perr := time.Parse(time.RFC3339Nano, resp.ExpiresAt); perr == nil {
			out.ExpiresAt = parsed
		}
	}
	return out, nil
}

// handleFinishLogin posts a FinishLogin request to the REST login-finish
// endpoint. For an mtls factor the server derives the lookup key from the
// verified TLS peer certificate; the lookup_key sent here is ignored for mtls.
func (h *authRESTHandler) handleFinishLogin(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*qrdbtransport.FinishLoginRequest)
	if !ok {
		return nil, errors.NewInvalidInput("authRESTHandler.handleFinishLogin",
			"invalid request type, expected *transport.FinishLoginRequest")
	}
	body := restFinishLoginRequest{
		SessionID:      r.SessionID,
		Type:           string(r.Type),
		LookupKey:      r.LookupKey,
		AltLookupKeys:  r.AltLookupKeys,
		Signature:      r.Signature,
		MethodMetadata: r.MethodMetadata,
	}
	// The signed challenge is in the body and the bearer in the answer (#3153).
	ctx = bodysecret.With(ctx)
	var resp restFinishLoginResponse
	if err := h.transport.doJSONRequest(ctx, http.MethodPost, "/api/v1/auth/login/finish", body, &resp); err != nil {
		return nil, err
	}
	inner := &qrdbtransport.FinishLoginResponse{
		Bearer:   resp.Bearer,
		FactorID: resp.FactorID,
	}
	if resp.ExpiresAt != "" {
		if parsed, perr := time.Parse(time.RFC3339Nano, resp.ExpiresAt); perr == nil {
			inner.ExpiresAt = parsed
		}
	}
	if resp.Identity != nil {
		inner.Identity = &qrdbtransport.Identity{
			Subject:  resp.Identity.Subject,
			TenantID: resp.Identity.TenantID,
			Roles:    resp.Identity.Roles,
		}
	}
	out := &sdktransport.FinishLoginResponse{
		FinishLoginResponse: inner,
		RefreshToken:        resp.RefreshToken,
	}
	if resp.RefreshExpiresAt != "" {
		if parsed, perr := time.Parse(time.RFC3339Nano, resp.RefreshExpiresAt); perr == nil {
			out.RefreshExpiresAt = parsed
		}
	}
	return out, nil
}
