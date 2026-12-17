// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/apimodule"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// xkmsPasskeyLoginRoutes are the go-xkms passkey (FIDO2) login routes whose
// successful answer carries a module-issued session token: the browser
// ceremony's finish, which answers {"token","refresh_token"}, and the SDK
// ceremony's finish, which answers {"success","token","username","message"}.
var xkmsPasskeyLoginRoutes = []string{
	"/api/v1/webauthn/login/finish",
	"/api/v1/webauthn/sdk/authentication/finish",
}

// go-xkms's session lifecycle routes. A client that logged in through the
// exchange holds provider-issued tokens and renews and logs out here.
const (
	xkmsRefreshRoute = "/api/v1/auth/refresh"
	xkmsLogoutRoute  = "/api/v1/auth/logout"
)

const (
	// xkmsSubjectKindKey is the identity metadata key go-xkms declares the
	// encoding of a token's Subject under (go-xkms auth.SubjectKindMetadataKey).
	// go-xkms stamps it on the refresh token; the access token's identity
	// does not carry it.
	xkmsSubjectKindKey = "sub_kind"
	// xkmsPasskeySubjectKind is the subject kind of a passkey login (go-xkms
	// auth.SubjectKindUserHandle): its Subject is the WebAuthn user handle,
	// the qrdb user id as 8 big-endian bytes in unpadded base64url.
	xkmsPasskeySubjectKind = "user_handle"
)

// xkmsLoginPlatformTokenModule answers the xkms module's PIV and passkey
// logins with platform tokens the node's own OIDC provider issues. The pinned
// module signs its session tokens on its own key backend, in a shape the
// node's platform validator does not accept and under a kid the node's JWKS
// does not publish; the node's current OIDC signing key must sign every token
// the node accepts. The module still checks the certificate or the passkey
// assertion; this wrapper only replaces the tokens of a login it accepted.
type xkmsLoginPlatformTokenModule struct {
	qrdbsdk.ServiceModule
	qrdbsdk.ModuleMCPToolPermissioner
	qrdbsdk.ModuleGRPCPublicMethodLister

	inner         qrdbsdk.ModuleAuthFallback
	server        *Server
	certRoutes    map[string]struct{}
	passkeyRoutes map[string]struct{}
	// revokeToken, when set, replaces the provider's RevokeSessionToken;
	// tests use it to fail one revocation.
	revokeToken func(ctx context.Context, provider *iam.OIDCProvider, token string) error
	// bearer authorizes the platform bearer a logout presents; its
	// validator is built on first use.
	bearer *platformBearerAuthenticator
	// loginFactors, when set, replaces the IAM WebAuthn factory as the
	// passkey login factor check; tests use it.
	loginFactors passkeyLoginFactorChecker
}

// passkeyLoginFactorChecker reports whether the credential a passkey login
// assertion was verified with is a live login factor of the user;
// *iam.WebAuthnServiceFactory is the production one.
type passkeyLoginFactorChecker interface {
	PasskeyLoginFactorActive(ctx context.Context, userID uint64, assertionBody []byte) (bool, error)
}

// passkeyFactors returns the passkey login factor check, or nil when the
// node has no WebAuthn factory.
func (m *xkmsLoginPlatformTokenModule) passkeyFactors() passkeyLoginFactorChecker {
	if m.loginFactors != nil {
		return m.loginFactors
	}
	c := m.server.iamComponents
	if c == nil {
		return nil
	}
	mgr, ok := c.GetWebAuthnManager().(*iam.XKMSWebAuthnManager)
	if !ok || mgr == nil {
		return nil
	}
	if factory := mgr.Factory(); factory != nil {
		return factory
	}
	return nil
}

// xkmsLoginPlatformTokenNilServerError is returned when the exchange is built
// without the node whose OIDC provider issues the platform tokens.
type xkmsLoginPlatformTokenNilServerError struct{}

func (e *xkmsLoginPlatformTokenNilServerError) Error() string {
	return "xkms login platform token: server is nil"
}

// xkmsLoginExchange describes how one kind of module login is answered with
// platform tokens.
type xkmsLoginExchange struct {
	// precheck, when set, refuses the login with 401 before IAM is
	// consulted.
	precheck func(r *http.Request) bool
	// resolve names the IAM user the accepted login belongs to from the
	// request and the module's buffered answer; nil refuses it with 401.
	resolve func(r *http.Request, buffered *bufferedResponseWriter, store *iam.IdentityStore) *iam.User
	// amr is the authentication methods the platform tokens claim.
	amr []string
	// attestation, when set, is the login's attestation result; its level
	// is carried on the tokens and frozen into the renewed session.
	attestation func() *iam.AttestationResult
	// replaceToken also replaces the body's token field, which go-xkms's
	// passkey clients read the session token from.
	replaceToken bool
	// passkey requires the credential the login asserted with to be a live
	// login factor of the resolved user: removing a passkey revokes its
	// factor before it deletes the credential, so a credential the module
	// still verifies is not proof the passkey may log in.
	passkey bool
}

// newXKMSLoginPlatformTokenModule wraps mod so that a successful login on one
// of certRoutes (client certificate) or passkeyRoutes (go-xkms passkey)
// answers with platform tokens issued by s's OIDC provider, and so that its
// bearer fallback accepts platform tokens first.
func newXKMSLoginPlatformTokenModule(s *Server, mod qrdbsdk.ServiceModule, certRoutes, passkeyRoutes []string) (qrdbsdk.ServiceModule, error) {
	if mod == nil {
		return nil, &apimodule.NilModuleError{}
	}
	if s == nil {
		return nil, &xkmsLoginPlatformTokenNilServerError{}
	}
	toolPermissions, ok := mod.(qrdbsdk.ModuleMCPToolPermissioner)
	if !ok {
		return nil, &apimodule.ModuleExtensionMissingError{Module: mod.Name(), Extension: "ModuleMCPToolPermissioner"}
	}
	authFallback, ok := mod.(qrdbsdk.ModuleAuthFallback)
	if !ok {
		return nil, &apimodule.ModuleExtensionMissingError{Module: mod.Name(), Extension: "ModuleAuthFallback"}
	}
	publicGRPC, ok := mod.(qrdbsdk.ModuleGRPCPublicMethodLister)
	if !ok {
		return nil, &apimodule.ModuleExtensionMissingError{Module: mod.Name(), Extension: "ModuleGRPCPublicMethodLister"}
	}

	return &xkmsLoginPlatformTokenModule{
		ServiceModule:                mod,
		ModuleMCPToolPermissioner:    toolPermissions,
		ModuleGRPCPublicMethodLister: publicGRPC,
		inner:                        authFallback,
		server:                       s,
		bearer:                       &platformBearerAuthenticator{server: s},
		certRoutes:                   routeSet(certRoutes),
		passkeyRoutes:                routeSet(passkeyRoutes),
	}, nil
}

func routeSet(routes []string) map[string]struct{} {
	set := make(map[string]struct{}, len(routes))
	for _, route := range routes {
		set[route] = struct{}{}
	}
	return set
}

// RegisterHTTP registers the module's routes, wrapping the public login
// routes named at construction with the platform-token exchange.
func (m *xkmsLoginPlatformTokenModule) RegisterHTTP(r *qrdbsdk.ModuleHTTPRegistrar) {
	if r == nil {
		return
	}
	bound := qrdbsdk.NewModuleHTTPRegistrar(
		r.Router,
		func(method, pattern string, perm qrdbsdk.Permission, h http.HandlerFunc) {
			r.Handle(method, pattern, perm, m.wrapLifecycleRoute(pattern, h))
		},
		func(method, pattern string, h http.HandlerFunc) {
			h = m.wrapLifecycleRoute(pattern, h)
			if _, ok := m.certRoutes[pattern]; ok {
				// The module route exists only under allow_unattested, so
				// these are the unattested claims of the quicbaas PIV login:
				// amr mtls, no acr, and the explicit software attestation
				// level of an admitted unattested certificate.
				h = m.exchangeLoginTokens(h, xkmsLoginExchange{
					precheck:    hasPeerCertificate,
					resolve:     resolveCertUser,
					amr:         []string{"mtls"},
					attestation: iam.UnattestedPIVCredential,
				})
			} else if _, ok := m.passkeyRoutes[pattern]; ok {
				// The exchange sees no attestation evidence, so a passkey
				// login claims amr webauthn and never hwk, with no acr.
				h = m.exchangeLoginTokens(h, xkmsLoginExchange{
					resolve:      m.resolvePasskeyUser,
					amr:          []string{"webauthn"},
					replaceToken: true,
					passkey:      true,
				})
			}
			r.HandlePublic(method, pattern, h)
		},
	)
	m.ServiceModule.RegisterHTTP(bound)
}

// AuthenticateHTTP accepts a platform bearer first and otherwise defers to
// the module's own fallback, so no bearer the module accepted is refused.
func (m *xkmsLoginPlatformTokenModule) AuthenticateHTTP(req *http.Request) (*qrdbsdk.Identity, error) {
	if authn, ok := newPlatformBearerAuthenticator(m.server).(*platformBearerAuthenticator); ok {
		identity, err := authn.authenticateAuthorization(req.Context(), req.Header.Get("Authorization"))
		if err == nil && identity != nil {
			return identity, nil
		}
	}
	return m.inner.AuthenticateHTTP(req)
}

// xkmsLifecycleBodyLimit caps the body a lifecycle wrapper reads before it
// decides who redeems the credential.
const xkmsLifecycleBodyLimit = 64 << 10

// wrapLifecycleRoute wraps go-xkms's refresh and logout routes; every other
// route is returned unchanged.
func (m *xkmsLoginPlatformTokenModule) wrapLifecycleRoute(pattern string, h http.HandlerFunc) http.HandlerFunc {
	switch pattern {
	case xkmsRefreshRoute:
		return m.platformRefresh(h)
	case xkmsLogoutRoute:
		return m.platformLogout(h)
	}
	return h
}

// lifecycleProvider returns the node's OIDC provider once IAM is published,
// or nil before then.
func (m *xkmsLoginPlatformTokenModule) lifecycleProvider() *iam.OIDCProvider {
	if m.server == nil || !m.server.iamReady.Load() || m.server.iamComponents == nil {
		return nil
	}
	return m.server.iamComponents.GetOIDCProvider()
}

// revokeSessionToken revokes token at provider.
func (m *xkmsLoginPlatformTokenModule) revokeSessionToken(ctx context.Context, provider *iam.OIDCProvider, token string) error {
	if m.revokeToken != nil {
		return m.revokeToken(ctx, provider, token)
	}
	return provider.RevokeSessionToken(ctx, token)
}

// readLifecycleBody reads the request body up to xkmsLifecycleBodyLimit and
// restores it, so next sees the body unchanged.
func readLifecycleBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, xkmsLifecycleBodyLimit))
	r.Body = io.NopCloser(bytes.NewReader(raw))
	return raw, err
}

// lifecycleRefreshToken returns the body's refresh_token, or "".
func lifecycleRefreshToken(raw []byte) string {
	var body struct {
		RefreshToken string `json:"refresh_token"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &body) != nil {
		return ""
	}
	return strings.TrimSpace(body.RefreshToken)
}

// lifecycleRequestURI is the htu a DPoP proof over r names.
func lifecycleRequestURI(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + r.URL.Path
}

// platformRefresh fronts go-xkms's refresh route. The login exchange replaced
// the module's tokens with the node OIDC provider's, so renewing those tokens
// belongs to the provider; a refresh credential the provider never issued is
// the module's own and still goes to the module, body unchanged
// (go-quicbaas#1665 review).
func (m *xkmsLoginPlatformTokenModule) platformRefresh(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := readLifecycleBody(w, r)
		if err != nil {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		provider := m.lifecycleProvider()
		token := lifecycleRefreshToken(raw)
		if provider == nil || token == "" {
			next(w, r)
			return
		}

		tokens, err := provider.RefreshSession(r.Context(), iam.SessionRefreshRequest{
			RefreshToken: token,
			DPoPProof:    r.Header.Get("DPoP"),
			DPoPMethod:   r.Method,
			DPoPURI:      lifecycleRequestURI(r),
			// The module's route renews login sessions only; an OAuth
			// client's refresh credential is renewed at /oauth2/token,
			// which authenticates the client.
			PlatformSessionOnly: true,
		})
		var unknown *iam.SessionRefreshUnknownTokenError
		if errors.As(err, &unknown) {
			next(w, r)
			return
		}
		if err != nil && !sessionRefreshRefused(err) {
			// A store or issuance failure says nothing about the
			// credential: the client keeps it and retries.
			slog.Default().Warn("xkms refresh: the session could not be renewed", "error", err)
			http.Error(w, "identity service unavailable", http.StatusServiceUnavailable)
			return
		}
		if err != nil || tokens == nil {
			http.Error(w, "invalid refresh token", http.StatusUnauthorized)
			return
		}

		expiresIn := int64(time.Until(tokens.ExpiresAt) / time.Second)
		if expiresIn < 0 {
			expiresIn = 0
		}
		out, err := json.Marshal(map[string]any{
			"access_token":  tokens.AccessToken,
			"refresh_token": tokens.RefreshToken,
			"token_type":    tokens.TokenType,
			"expires_in":    expiresIn,
		})
		if err != nil {
			http.Error(w, "token issuance failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	}
}

// sessionRefreshRefused reports whether err is the provider rejecting the
// presented credential, as opposed to failing to decide.
func sessionRefreshRefused(err error) bool {
	var rejected *iam.SessionRefreshRejectedError
	var dpopRequired *iam.SessionRefreshDPoPRequiredError
	var dpopMismatch *iam.SessionRefreshDPoPMismatchError
	var tokenRequired *iam.SessionRefreshTokenRequiredError
	return errors.As(err, &rejected) || errors.As(err, &dpopRequired) ||
		errors.As(err, &dpopMismatch) || errors.As(err, &tokenRequired)
}

// platformLogout fronts go-xkms's logout route. The login exchange replaced
// the module's tokens with the node OIDC provider's, so logging out a platform
// bearer revokes it, and the provider-issued refresh credential in the body,
// at the provider; a module-issued bearer still goes to the module, body
// unchanged (go-quicbaas#1665 review).
func (m *xkmsLoginPlatformTokenModule) platformLogout(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := readLifecycleBody(w, r)
		if err != nil {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		provider := m.lifecycleProvider()
		if provider == nil {
			next(w, r)
			return
		}
		identity, err := m.authorizeLogoutBearer(r)
		var binding *platformtoken.CertificateBindingError
		switch {
		case errors.As(err, &binding):
			// A platform bearer bound to another client certificate is
			// refused outright, never handed to the module.
			http.Error(w, "invalid token", http.StatusUnauthorized)
			return
		case err != nil && platformBearerStoreUnavailable(err):
			http.Error(w, "identity service unavailable", http.StatusServiceUnavailable)
			return
		case err != nil || identity == nil:
			next(w, r)
			return
		}

		ctx := tenantctx.WithTenant(r.Context(), identity.TenantID)
		// The refresh credential is revoked first: while it fails, the
		// bearer stays live, so the client can retry the same logout. Once
		// it is revoked, a retry revokes it again harmlessly.
		if refresh := lifecycleRefreshToken(raw); refresh != "" {
			// A refresh credential the provider never issued is not its to
			// revoke; RevokeSessionToken reports that as not found, and a
			// lookup that failed as that failure.
			if err := m.revokeSessionToken(ctx, provider, refresh); err != nil && !dberrors.IsNotFound(err) {
				http.Error(w, "logout failed", http.StatusInternalServerError)
				return
			}
		}
		bearer := strings.Fields(r.Header.Get("Authorization"))[1]
		if err := m.revokeSessionToken(ctx, provider, bearer); err != nil {
			http.Error(w, "logout failed", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// authorizeLogoutBearer validates the request's platform bearer the way the
// request-aware guard does: signature, DPoP proof, liveness, and a
// cnf.x5t#S256 binding compared with the request's client certificate.
func (m *xkmsLoginPlatformTokenModule) authorizeLogoutBearer(r *http.Request) (*platformtoken.AuthorizedContext, error) {
	authn := m.bearer
	if authn == nil {
		authn = &platformBearerAuthenticator{server: m.server}
	}
	validator, err := authn.resolveValidator(r.Context())
	if err != nil {
		return nil, err
	}
	ac, err := validator.AuthorizeRequest(r, "")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(ac.TenantID) == "" {
		return nil, &PlatformBearerTenantRequiredError{}
	}
	return ac, nil
}

// hasPeerCertificate reports whether the request presented a client
// certificate.
func hasPeerCertificate(r *http.Request) bool {
	return r.TLS != nil && len(r.TLS.PeerCertificates) > 0 && r.TLS.PeerCertificates[0] != nil
}

// resolveCertUser names the IAM user whose PIV thumbprint is the verified
// client certificate's.
func resolveCertUser(r *http.Request, _ *bufferedResponseWriter, store *iam.IdentityStore) *iam.User {
	if !hasPeerCertificate(r) {
		return nil
	}
	leaf := r.TLS.PeerCertificates[0]
	ctx := r.Context()
	spkiThumbprint := qrdbsdk.ComputeSPKIThumbprint(leaf)
	legacyDigest := sha256.Sum256(leaf.Raw)
	legacyThumbprint := hex.EncodeToString(legacyDigest[:])
	user, err := store.GetUserByPIVThumbprint(ctx, spkiThumbprint)
	if err != nil || user == nil {
		user, err = store.GetUserByPIVThumbprint(ctx, legacyThumbprint)
	}
	if err != nil || user == nil || !loginTenantMatches(r, user.TenantID) {
		return nil
	}
	return user
}

// resolvePasskeyUser names the IAM user a go-xkms passkey login belongs to.
// The identity comes only from the module's own token, verified by the
// module's bearer fallback; the body's username is never trusted, and its
// user_id, when present, must agree with the token.
func (m *xkmsLoginPlatformTokenModule) resolvePasskeyUser(r *http.Request, buffered *bufferedResponseWriter, store *iam.IdentityStore) *iam.User {
	var answer struct {
		Token  string `json:"token"`
		UserID string `json:"user_id"`
	}
	if err := json.Unmarshal(buffered.body.Bytes(), &answer); err != nil || strings.TrimSpace(answer.Token) == "" {
		return nil
	}
	verify := r.Clone(r.Context())
	verify.Header.Set("Authorization", "Bearer "+answer.Token)
	identity, err := m.inner.AuthenticateHTTP(verify)
	if err != nil || identity == nil {
		return nil
	}
	// The passkey routes mint through go-xkms's WebAuthn token adapter, so
	// the Subject is the user handle. An identity that declares any other
	// encoding is refused, never reinterpreted.
	if kind, declared := identity.Metadata[xkmsSubjectKindKey]; declared && kind != xkmsPasskeySubjectKind {
		return nil
	}
	handle, err := base64.RawURLEncoding.DecodeString(identity.Subject)
	if err != nil || len(handle) != 8 {
		return nil
	}
	// The ceremony's own answer names the account it authenticated; when it
	// does, it must be the token's subject.
	if answer.UserID != "" && !passkeyHandleMatches(answer.UserID, handle) {
		return nil
	}
	user, err := store.GetUser(r.Context(), identity.TenantID, binary.BigEndian.Uint64(handle))
	if err != nil || user == nil || !loginTenantMatches(r, user.TenantID) {
		return nil
	}
	return user
}

// passkeyHandleMatches reports whether encoded, the user_id a go-xkms
// ceremony answers (base64, padded or not), decodes to handle.
func passkeyHandleMatches(encoded string, handle []byte) bool {
	for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.StdEncoding, base64.RawStdEncoding} {
		if decoded, err := enc.DecodeString(encoded); err == nil {
			return bytes.Equal(decoded, handle)
		}
	}
	return false
}

// exchangeLoginTokens runs next and, when it answered 200, replaces the
// module's tokens with platform tokens for the IAM user ex resolves. Every
// other outcome is passed through or fails closed: a 200 whose user cannot be
// resolved becomes 401 and none of the module's tokens reach the client.
func (m *xkmsLoginPlatformTokenModule) exchangeLoginTokens(next http.HandlerFunc, ex xkmsLoginExchange) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var assertion []byte
		if ex.passkey {
			raw, err := readLifecycleBody(w, r)
			if err != nil {
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			assertion = raw
		}
		rec := newBufferedResponseWriter()
		next(rec, r)
		if rec.status != http.StatusOK {
			rec.copyTo(w)
			return
		}

		if ex.precheck != nil && !ex.precheck(r) {
			http.Error(w, "authentication failed", http.StatusUnauthorized)
			return
		}

		if !m.server.iamReady.Load() || m.server.iamComponents == nil {
			http.Error(w, "identity service unavailable", http.StatusServiceUnavailable)
			return
		}
		store := m.server.iamComponents.GetIdentityStore()
		provider := m.server.iamComponents.GetOIDCProvider()
		if store == nil || provider == nil {
			http.Error(w, "identity service unavailable", http.StatusServiceUnavailable)
			return
		}

		user := ex.resolve(r, rec, store)
		if user == nil {
			http.Error(w, "authentication failed", http.StatusUnauthorized)
			return
		}
		if ex.passkey {
			factors := m.passkeyFactors()
			if factors == nil {
				http.Error(w, "identity service unavailable", http.StatusServiceUnavailable)
				return
			}
			active, err := factors.PasskeyLoginFactorActive(tenantctx.WithTenant(r.Context(), user.TenantID), user.ID, assertion)
			if err != nil {
				slog.Default().Warn("passkey login: the login factor could not be read",
					"tenant_id", user.TenantID, "error", err)
				http.Error(w, "identity service unavailable", http.StatusServiceUnavailable)
				return
			}
			if !active {
				http.Error(w, "authentication failed", http.StatusUnauthorized)
				return
			}
		}

		opts := iam.HardwareTokenOptions{User: user, AMR: ex.amr}
		if ex.attestation != nil {
			opts.Attestation = ex.attestation()
		}
		tokens, err := provider.IssueHardwareTokens(r.Context(), opts)
		var disabled *iam.SessionPrincipalDisabledError
		if errors.As(err, &disabled) {
			http.Error(w, "authentication failed", http.StatusUnauthorized)
			return
		}
		if err != nil || tokens == nil {
			http.Error(w, "token issuance failed", http.StatusInternalServerError)
			return
		}

		var payload map[string]any
		if err := json.Unmarshal(rec.body.Bytes(), &payload); err != nil || payload == nil {
			http.Error(w, "login response is not a JSON object", http.StatusBadGateway)
			return
		}
		if ex.replaceToken {
			// go-xkms's passkey clients, xkey auth login among them, read
			// the session token from token.
			payload["token"] = tokens.AccessToken
		}
		payload["access_token"] = tokens.AccessToken
		payload["id_token"] = tokens.IDToken
		payload["refresh_token"] = tokens.RefreshToken
		payload["token_type"] = tokens.TokenType
		payload["expires_in"] = tokens.ExpiresIn
		out, err := json.Marshal(payload)
		if err != nil {
			http.Error(w, "token issuance failed", http.StatusInternalServerError)
			return
		}

		for key, values := range rec.header {
			if http.CanonicalHeaderKey(key) == "Content-Length" {
				continue
			}
			w.Header()[key] = append([]string(nil), values...)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	}
}

// loginTenantMatches reports whether userTenant is the tenant the request is
// bound to. With no tenant bound, only a system-tenant user matches.
func loginTenantMatches(r *http.Request, userTenant string) bool {
	bound, ok := tenantctx.Lookup(r.Context())
	if !ok || bound == "" {
		return userTenant == "" || tenantctx.IsSystem(userTenant)
	}
	return userTenant == bound
}

// bufferedResponseWriter records a handler's status, headers and body so the
// exchange can inspect them before anything reaches the client.
type bufferedResponseWriter struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
}

func newBufferedResponseWriter() *bufferedResponseWriter {
	return &bufferedResponseWriter{header: make(http.Header), status: http.StatusOK}
}

func (b *bufferedResponseWriter) Header() http.Header { return b.header }

func (b *bufferedResponseWriter) WriteHeader(status int) {
	if b.wroteHeader {
		return
	}
	b.wroteHeader = true
	b.status = status
}

func (b *bufferedResponseWriter) Write(p []byte) (int, error) {
	if !b.wroteHeader {
		b.WriteHeader(http.StatusOK)
	}
	return b.body.Write(p)
}

// copyTo writes the recorded response to w unchanged.
func (b *bufferedResponseWriter) copyTo(w http.ResponseWriter) {
	for key, values := range b.header {
		w.Header()[key] = append([]string(nil), values...)
	}
	w.WriteHeader(b.status)
	_, _ = w.Write(b.body.Bytes())
}
