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

package grpc

import (
	"context"
	"strings"
	"time"

	"google.golang.org/grpc"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// Auth service prefix for routing.
const (
	authServicePrefix = "quicbaas.Auth"
)

// isAuthService checks if the service name is an Auth service.
func isAuthService(svc string) bool {
	return strings.HasPrefix(svc, authServicePrefix)
}

// authHandler handles Auth service requests by converting between SDK types and protobuf types.
type authHandler struct {
	conn *grpc.ClientConn
}

// newAuthHandler creates a new Auth handler.
func newAuthHandler(conn *grpc.ClientConn) *authHandler {
	return &authHandler{conn: conn}
}

// handleRequest routes Auth requests to the appropriate handler based on method name.
func (h *authHandler) handleRequest(ctx context.Context, svc, method string, req interface{}) (interface{}, error) {
	verb, ok := authVerbs[method]
	if !ok {
		return nil, errors.NewUnimplemented("authHandler.handleRequest",
			"unsupported method: "+method)
	}
	return verb(h, ctx, req)
}

// authVerb serves one quicbaas.Auth method.
type authVerb func(h *authHandler, ctx context.Context, req interface{}) (interface{}, error)

// quicbaasAuthVerb adapts a verb served by the QuicBaaS service.
func quicbaasAuthVerb(fn func(*authHandler, context.Context, pb.QuicBaaSClient, interface{}) (interface{}, error)) authVerb {
	return func(h *authHandler, ctx context.Context, req interface{}) (interface{}, error) {
		return fn(h, ctx, pb.NewQuicBaaSClient(h.conn), req)
	}
}

// authVerbs routes each quicbaas.Auth method to its handler.
var authVerbs = map[string]authVerb{
	"Login":                   quicbaasAuthVerb((*authHandler).handleLogin),
	"Logout":                  quicbaasAuthVerb((*authHandler).handleLogout),
	"RefreshToken":            quicbaasAuthVerb((*authHandler).handleRefreshToken),
	"ValidateToken":           quicbaasAuthVerb((*authHandler).handleValidateToken),
	"IntrospectToken":         quicbaasAuthVerb((*authHandler).handleIntrospectToken),
	"BeginLogin":              (*authHandler).handleBeginLogin,
	"FinishLogin":             (*authHandler).handleFinishLogin,
	"BeginFederatedLogin":     (*authHandler).handleBeginFederatedLogin,
	"HandleFederatedCallback": (*authHandler).handleHandleFederatedCallback,
	"ListProviders":           (*authHandler).handleListProviders,
	"GetProvider":             (*authHandler).handleGetProvider,
	"GetSession":              (*authHandler).handleGetSession,
	"RevokeSession":           (*authHandler).handleRevokeSession,
	"GetJWKS":                 refuseAuthVerb("GetJWKS", "the server has no gRPC RPC for the JWKS"),
	"GetOpenIDConfiguration":  refuseAuthVerb("GetOpenIDConfiguration", "the server has no gRPC RPC for the OpenID configuration"),
	// The SDK verbs mean the caller's own sessions; the RPCs, sent with no
	// tenant and no user, act on exactly those (#1842).
	"ListSessions":      (*authHandler).handleListSessions,
	"RevokeAllSessions": (*authHandler).handleRevokeAllSessions,
}

// handleLogin is the retired legacy username/password login verb. The locked
// architecture has no passwords; authentication is cert/factor-based. This
// path previously submitted an empty password to the server, which is unsafe.
// It now fails closed with a typed PasswordLoginUnsupportedError directing the
// caller to the unified login ceremony (BeginLogin/FinishLogin) with an mtls,
// fido2, or piv factor. The method is retained so the router and downstream
// callers keep compiling; it never reaches the network.
func (h *authHandler) handleLogin(_ context.Context, _ pb.QuicBaaSClient, _ interface{}) (interface{}, error) {
	return nil, errors.NewPasswordLoginUnsupported("authHandler.handleLogin")
}

// handleLogout handles Logout requests.
func (h *authHandler) handleLogout(ctx context.Context, client pb.QuicBaaSClient, req interface{}) (interface{}, error) {
	var accessToken string

	switch r := req.(type) {
	case *service.LogoutRequest:
		accessToken = r.AccessToken
	default:
		return nil, errors.NewInvalidInput("authHandler.handleLogout",
			"invalid request type, expected *service.LogoutRequest")
	}

	// Convert to protobuf request.
	pbReq := &pb.LogoutRequest{
		AccessToken: accessToken,
	}

	// Call gRPC.
	_, err := client.Logout(ctx, pbReq)
	if err != nil {
		return nil, convertSessionEndError(err, "authHandler.handleLogout")
	}

	return nil, nil
}

// handleRefreshToken handles RefreshToken requests.
func (h *authHandler) handleRefreshToken(ctx context.Context, client pb.QuicBaaSClient, req interface{}) (interface{}, error) {
	var refreshToken string

	switch r := req.(type) {
	case *service.RefreshTokenRequest:
		refreshToken = r.RefreshToken
	default:
		return nil, errors.NewInvalidInput("authHandler.handleRefreshToken",
			"invalid request type, expected *service.RefreshTokenRequest")
	}

	// Convert to protobuf request.
	pbReq := &pb.RefreshTokenRequest{
		RefreshToken: refreshToken,
	}

	// Call gRPC.
	pbResp, err := client.RefreshToken(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "authHandler.handleRefreshToken")
	}

	// Convert protobuf response to SDK response. Timestamps are Unix seconds
	// (matching service.RefreshTokenResponse), and the rotated refresh
	// credential is carried back so the caller can persist it.
	return &service.ExtendedRefreshTokenResponse{
		AccessToken:  pbResp.GetAccessToken(),
		ExpiresAt:    time.Unix(pbResp.GetExpiresAt(), 0),
		TokenType:    pbResp.GetTokenType(),
		RefreshToken: pbResp.GetRefreshToken(),
	}, nil
}

// handleValidateToken handles ValidateToken requests.
func (h *authHandler) handleValidateToken(ctx context.Context, client pb.QuicBaaSClient, req interface{}) (interface{}, error) {
	var accessToken string

	switch r := req.(type) {
	case *service.ValidateTokenRequest:
		accessToken = r.AccessToken
	default:
		return nil, errors.NewInvalidInput("authHandler.handleValidateToken",
			"invalid request type, expected *service.ValidateTokenRequest")
	}

	// Convert to protobuf request.
	pbReq := &pb.ValidateTokenRequest{
		AccessToken: accessToken,
	}

	// Call gRPC.
	pbResp, err := client.ValidateToken(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "authHandler.handleValidateToken")
	}

	// Convert protobuf response to SDK response. The server fills
	// expires_at with Unix seconds (service.ValidateTokenResponse.ExpiresAt).
	return &service.TokenClaims{
		Valid:     pbResp.GetValid(),
		UserID:    pbResp.GetUserId(),
		Username:  pbResp.GetUsername(),
		TenantID:  pbResp.GetTenantId(),
		Roles:     pbResp.GetRoles(),
		ExpiresAt: time.Unix(pbResp.GetExpiresAt(), 0),
	}, nil
}

// handleIntrospectToken handles IntrospectToken requests. The server sends
// times as Unix seconds, 0 when unset; an inactive token arrives as
// active=false alone and is returned as exactly that.
func (h *authHandler) handleIntrospectToken(ctx context.Context, client pb.QuicBaaSClient, req interface{}) (interface{}, error) {
	r, ok := req.(*service.IntrospectTokenRequest)
	if !ok {
		return nil, errors.NewInvalidInput("authHandler.handleIntrospectToken",
			"invalid request type, expected *service.IntrospectTokenRequest")
	}

	pbResp, err := client.IntrospectToken(ctx, &pb.IntrospectTokenRequest{Token: r.Token})
	if err != nil {
		return nil, convertGRPCError(err, "authHandler.handleIntrospectToken")
	}
	if !pbResp.GetActive() {
		return &service.TokenIntrospection{Active: false}, nil
	}

	return &service.TokenIntrospection{
		Active:       true,
		Scope:        pbResp.GetScope(),
		ClientID:     pbResp.GetClientId(),
		Username:     pbResp.GetUsername(),
		TokenType:    pbResp.GetTokenType(),
		ExpiresAt:    timeFromUnix(pbResp.GetExpiresAt()),
		IssuedAt:     timeFromUnix(pbResp.GetIssuedAt()),
		NotBefore:    timeFromUnix(pbResp.GetNotBefore()),
		Subject:      pbResp.GetSubject(),
		Audience:     pbResp.GetAudience(),
		Issuer:       pbResp.GetIssuer(),
		JTI:          pbResp.GetJti(),
		AttestLevel:  pbResp.GetAttestLevel(),
		AttestAAGUID: pbResp.GetAttestAaguid(),
	}, nil
}

// handleBeginLogin routes the unified login ceremony BeginLogin step to the
// gRPC Login service. The request/response are go-qrdb transport types.
func (h *authHandler) handleBeginLogin(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*qrdbtransport.BeginLoginRequest)
	if !ok {
		return nil, errors.NewInvalidInput("authHandler.handleBeginLogin",
			"invalid request type, expected *transport.BeginLoginRequest")
	}
	client := pb.NewLoginClient(h.conn)
	pbResp, err := client.BeginLogin(ctx, &pb.BeginLoginRequest{
		Type:     string(r.Type),
		Hint:     r.Hint,
		TenantId: r.TenantID,
	})
	if err != nil {
		return nil, convertGRPCError(err, "authHandler.handleBeginLogin")
	}
	out := &qrdbtransport.BeginLoginResponse{
		SessionID:         pbResp.GetSessionId(),
		Nonce:             pbResp.GetNonce(),
		ChallengeMetadata: pbResp.GetChallengeMetadata(),
	}
	if ts := pbResp.GetExpiresAt(); ts != "" {
		if parsed, perr := time.Parse(time.RFC3339Nano, ts); perr == nil {
			out.ExpiresAt = parsed
		}
	}
	return out, nil
}

// handleFinishLogin routes the unified login ceremony FinishLogin step to the
// gRPC Login service. For an mtls factor the server derives the lookup key
// from the verified peer certificate; the lookup_key here is ignored server
// side for mtls over the network.
func (h *authHandler) handleFinishLogin(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*qrdbtransport.FinishLoginRequest)
	if !ok {
		return nil, errors.NewInvalidInput("authHandler.handleFinishLogin",
			"invalid request type, expected *transport.FinishLoginRequest")
	}
	client := pb.NewLoginClient(h.conn)
	pbResp, err := client.FinishLogin(ctx, &pb.FinishLoginRequest{
		SessionId:      r.SessionID,
		Type:           string(r.Type),
		LookupKey:      r.LookupKey,
		AltLookupKeys:  r.AltLookupKeys,
		Signature:      r.Signature,
		MethodMetadata: r.MethodMetadata,
	})
	if err != nil {
		return nil, convertGRPCError(err, "authHandler.handleFinishLogin")
	}
	inner := &qrdbtransport.FinishLoginResponse{
		Bearer:   pbResp.GetBearer(),
		FactorID: pbResp.GetFactorId(),
	}
	if ts := pbResp.GetExpiresAt(); ts != "" {
		if parsed, perr := time.Parse(time.RFC3339Nano, ts); perr == nil {
			inner.ExpiresAt = parsed
		}
	}
	if id := pbResp.GetIdentity(); id != nil {
		inner.Identity = &qrdbtransport.Identity{
			Subject:  id.GetSubject(),
			TenantID: id.GetTenantId(),
			Roles:    id.GetRoles(),
		}
	}
	out := &sdktransport.FinishLoginResponse{
		FinishLoginResponse: inner,
		RefreshToken:        pbResp.GetRefreshToken(),
	}
	if ts := pbResp.GetRefreshExpiresAt(); ts != "" {
		if parsed, perr := time.Parse(time.RFC3339Nano, ts); perr == nil {
			out.RefreshExpiresAt = parsed
		}
	}
	return out, nil
}
